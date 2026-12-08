package system

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"codecombo/server/config"
	"codecombo/server/diagnostics"
	"codecombo/server/filestore"
	"codecombo/server/middleware"
	"codecombo/server/store"
)

// 终端事件取证端点（P-20261207-3）测试面（client-report 同族形态复用）：
//   - 入站契约：Content-Type 415 / 256KB 413 / typed 白名单（未知字段/kind 枚举/
//     schemaVersion 拒收）/ 超 50 条截最新 50 / sessionId 截 64 原样保留（不过
//     UUID 模板——pane 归因）/ detail 截 200 / cookie 属性族；
//   - sid 复用语义（评审必改①）：入站未过期 cookie 复用不重铸不重设——同批双
//     POST（client-report → terminal-events）回归：两份载荷同 sid，导出双条目
//     均 attached；
//   - 导出关联：terminalEvents 参数三态（off=无条目 / absent+reason / attached
//     入 zip 且 sessionId+detail 逐值脱敏）；
//   - 鉴权四层（LockCSRF → Lock → TokenAuth → AgentGuard）逐层行为；
//   - 审计只记 size/events 元数据；
//   - 登记断言（autosnap_test.go:628 先例）：probe derived 清单 + CONDITIONAL 注记。

// terminalEventsTestRouter diagTestRouter 同款装配 + POST 路由 + 会话窗复位
func terminalEventsTestRouter(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	r, dir := diagTestRouter(t)
	r.POST("/api/system/diagnostics/terminal-events", PostDiagnosticsTerminalEvents)
	resetClientReportStore()
	t.Cleanup(resetClientReportStore)
	return r, dir
}

func postTerminalEventsRaw(t *testing.T, r *gin.Engine, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/system/diagnostics/terminal-events", strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func postTerminalEventsJSON(t *testing.T, r *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postTerminalEventsRaw(t, r, "application/json", body)
}

func validTerminalEventsJSON(n int) string {
	var b strings.Builder
	b.WriteString(`{"schemaVersion":1,"generatedAt":"2026-12-07T09:00:00Z","events":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"ts":"2026-12-07T08:59:%02dZ","kind":"visibilityHeal","sessionId":"pane-%d","detail":"applied backlog=%d geom=true"}`, i%60, i%3, i)
	}
	b.WriteString(`]}`)
	return b.String()
}

// 1. Content-Type 必须 JSON
func TestTerminalEventsContentTypeEnforced(t *testing.T) {
	r, _ := terminalEventsTestRouter(t)
	if w := postTerminalEventsRaw(t, r, "text/plain", validTerminalEventsJSON(1)); w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain = %d, want 415", w.Code)
	}
	if w := postTerminalEventsRaw(t, r, "", validTerminalEventsJSON(1)); w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("missing content-type = %d, want 415", w.Code)
	}
	if w := postTerminalEventsRaw(t, r, "application/json; charset=utf-8", validTerminalEventsJSON(1)); w.Code != http.StatusOK {
		t.Fatalf("json+charset = %d body=%s", w.Code, w.Body.String())
	}
}

// 2. body 上限 256KB
func TestTerminalEventsBodyCap(t *testing.T) {
	r, _ := terminalEventsTestRouter(t)
	big := `{"schemaVersion":1,"generatedAt":"2026-12-07T09:00:00Z","events":[{"ts":"2026-12-07T08:59:00Z","kind":"fitDeep","sessionId":"s","detail":"` + strings.Repeat("x", 300*1024) + `"}]}`
	if w := postTerminalEventsJSON(t, r, big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("300KB payload = %d, want 413 body=%s", w.Code, w.Body.String())
	}
	if w := postTerminalEventsJSON(t, r, validTerminalEventsJSON(3)); w.Code != http.StatusOK {
		t.Fatalf("small payload = %d body=%s", w.Code, w.Body.String())
	}
}

// 3. typed 白名单：未知字段拒收；非法 kind 枚举拒收；schemaVersion 错误拒收
func TestTerminalEventsWhitelistRejects(t *testing.T) {
	r, _ := terminalEventsTestRouter(t)
	if w := postTerminalEventsJSON(t, r, `{"schemaVersion":1,"generatedAt":"","events":[],"extra":1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown top-level field = %d body=%s, want 400", w.Code, w.Body.String())
	}
	if w := postTerminalEventsJSON(t, r, `{"schemaVersion":1,"generatedAt":"","events":[{"ts":"","kind":"nope","sessionId":"s"}]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid kind = %d body=%s, want 400", w.Code, w.Body.String())
	}
	if w := postTerminalEventsJSON(t, r, `{"schemaVersion":2,"generatedAt":"","events":[]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("wrong schemaVersion = %d body=%s, want 400", w.Code, w.Body.String())
	}
	// 八值 kind 白名单全部合法
	for _, kind := range []string{"lruRemount", "visibilityHeal", "fitDeep", "stormHeal", "redrawCall", "webglContextLoss", "connectingOn", "connectingOff"} {
		body := fmt.Sprintf(`{"schemaVersion":1,"generatedAt":"","events":[{"ts":"2026-12-07T08:59:00Z","kind":%q,"sessionId":"pane-1"}]}`, kind)
		if w := postTerminalEventsJSON(t, r, body); w.Code != http.StatusOK {
			t.Fatalf("kind %s = %d body=%s, want 200", kind, w.Code, w.Body.String())
		}
		resetClientReportStore()
	}
}

// 4. 超 50 条截最新 50 不拒收（unshift 序前 50 = 最新 50）
func TestTerminalEventsCapsToLatest50(t *testing.T) {
	r, _ := terminalEventsTestRouter(t)
	w := postTerminalEventsJSON(t, r, validTerminalEventsJSON(80))
	if w.Code != http.StatusOK {
		t.Fatalf("80 events = %d body=%s, want 200 (truncate not reject)", w.Code, w.Body.String())
	}
	ck := diagSessionCookieOf(t, w)
	// 端点截断语义：入环后最新 50（unshift 序前 50 = 原序第 0~49 条保留）
	rec := lookupTerminalEvents(ck.Value, time.Now())
	if rec == nil {
		t.Fatal("stored report missing")
	}
	if len(rec.Events) != diagTerminalEventsListLimit {
		t.Fatalf("stored events = %d, want %d", len(rec.Events), diagTerminalEventsListLimit)
	}
	if rec.Events[0].Detail != fmt.Sprintf("applied backlog=%d geom=true", 0) || rec.Events[49].Detail != fmt.Sprintf("applied backlog=%d geom=true", 49) {
		t.Fatalf("kept wrong slice: first=%q last=%q", rec.Events[0].Detail, rec.Events[49].Detail)
	}
}

// 5. 字段界：sessionId 截 64 原样保留（不过 UUID 模板）；detail 截 200；ts 归一
func TestTerminalEventsFieldBounds(t *testing.T) {
	resetClientReportStore()
	longSession := strings.Repeat("a", 100) + " DEADBEEF-1234-5678-90ab-cdef12345678"
	longDetail := strings.Repeat("d", 500)
	var rep ServerTerminalEventsReport
	body := fmt.Sprintf(`{"schemaVersion":1,"generatedAt":"bogus","events":[{"ts":"2026-12-07T08:59:00.123Z","kind":"lruRemount","sessionId":%q,"detail":%q}]}`,
		strings.ReplaceAll(longSession, `"`, ``), longDetail)
	if err := json.Unmarshal([]byte(body), &rep); err != nil {
		t.Fatal(err)
	}
	if err := rep.normalize(time.Now()); err != nil {
		t.Fatal(err)
	}
	e := rep.Events[0]
	if len(e.SessionID) != diagSessionIDMax || !strings.HasPrefix(e.SessionID, strings.Repeat("a", 64)) {
		t.Fatalf("sessionId must be truncated to 64 verbatim (no UUID templating), got len=%d %q", len(e.SessionID), e.SessionID)
	}
	if strings.Contains(e.SessionID, ":id") {
		t.Fatal("server must not template-mangle sessionId (pane attribution stays)")
	}
	if len(e.Detail) != diagTerminalDetailMax {
		t.Fatalf("detail must be truncated to %d, got %d", diagTerminalDetailMax, len(e.Detail))
	}
	if e.Ts != "2026-12-07T08:59:00Z" {
		t.Fatalf("ts must normalize to RFC3339, got %q", e.Ts)
	}
	if !strings.HasPrefix(rep.GeneratedAt, "20") {
		t.Fatalf("bogus generatedAt must fall back to server time, got %q", rep.GeneratedAt)
	}
}

// 6. cookie 属性族（HttpOnly/Path 最小暴露/Max-Age=300/SameSite=Strict）
func TestTerminalEventsCookieAttrs(t *testing.T) {
	r, _ := terminalEventsTestRouter(t)
	w := postTerminalEventsJSON(t, r, validTerminalEventsJSON(1))
	ck := diagSessionCookieOf(t, w)
	if !ck.HttpOnly || ck.Path != "/api/system/diagnostics" || ck.MaxAge != int(diagClientReportTTL.Seconds()) || ck.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie attrs = %+v", ck)
	}
}

// 7. 鉴权四层（clientReportAuthRouter 同构装配 + 本端点路由）
func terminalEventsAuthRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ds := filestore.New(t.TempDir())
	store.SetDefault(store.New(ds))
	t.Cleanup(func() { store.SetDefault(nil) })
	r := gin.New()
	r.Use(middleware.LockCSRF(), middleware.LockMiddlewareWithCookie(), middleware.TokenAuthMiddleware(), middleware.AgentGuard())
	r.POST("/api/system/diagnostics/terminal-events", PostDiagnosticsTerminalEvents)
	resetClientReportStore()
	t.Cleanup(resetClientReportStore)
	return r
}

func postTerminalEventsAuthed(t *testing.T, r *gin.Engine, origin, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/system/diagnostics/terminal-events", strings.NewReader(validTerminalEventsJSON(1)))
	req.Host = "127.0.0.1:9999"
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set(middleware.LockHeaderName, token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestTerminalEventsAuthFourLayers(t *testing.T) {
	r := terminalEventsAuthRouter(t)

	// ① 锁未配置：fail-closed 423
	if w := postTerminalEventsAuthed(t, r, "http://127.0.0.1:9999", ""); w.Code != http.StatusLocked {
		t.Fatalf("lock unconfigured: status = %d body=%s, want 423", w.Code, w.Body.String())
	}

	// ② 已配置但关闭：同源 POST 放行
	if err := store.Get().Lock.SetupPassword("correct horse"); err != nil {
		t.Fatalf("setup lock: %v", err)
	}
	off := store.Get().Lock.GetConfig()
	off.Enabled = false
	if err := store.Get().Lock.SaveConfig(off); err != nil {
		t.Fatalf("save lock config: %v", err)
	}
	if w := postTerminalEventsAuthed(t, r, "http://127.0.0.1:9999", ""); w.Code != http.StatusOK {
		t.Fatalf("lock disabled: status = %d body=%s", w.Code, w.Body.String())
	}

	// ③ 开锁后无凭据 → 423
	cfg := store.Get().Lock.GetConfig()
	cfg.Enabled = true
	if err := store.Get().Lock.SaveConfig(cfg); err != nil {
		t.Fatalf("save lock config: %v", err)
	}
	if w := postTerminalEventsAuthed(t, r, "http://127.0.0.1:9999", ""); w.Code != http.StatusLocked {
		t.Fatalf("no credential: status = %d, want 423", w.Code)
	}

	// ④ 有效锁令牌 + 跨源写 → 403
	token, err := store.Get().Lock.IssueToken()
	if err != nil {
		t.Fatal(err)
	}
	if w := postTerminalEventsAuthed(t, r, "http://evil.example", token); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin write: status = %d, want 403", w.Code)
	}

	// ⑤ 同源 + 有效锁令牌 → 200 + 会话 cookie
	w := postTerminalEventsAuthed(t, r, "http://127.0.0.1:9999", token)
	if w.Code != http.StatusOK {
		t.Fatalf("same-origin authed: status = %d body=%s", w.Code, w.Body.String())
	}
	diagSessionCookieOf(t, w)
}

// 8. 同批双 POST 回归（评审必改①）：client-report 铸 sid 后 terminal-events 带
// cookie 复用不重铸不重设——导出双条目均 attached（任一腿重铸都会打回另一腿）
func TestSameBatchDoublePostCorrelatesBothEntries(t *testing.T) {
	r, _ := terminalEventsTestRouter(t)
	r.POST("/api/system/diagnostics/client-report", PostDiagnosticsClientReport)

	// 第一腿：client-report（无 cookie）→ 新铸 sid1 + Set-Cookie
	w1 := postClientReportJSON(t, r, validClientReportJSON(1))
	if w1.Code != http.StatusOK {
		t.Fatalf("client-report = %d body=%s", w1.Code, w1.Body.String())
	}
	ck := diagSessionCookieOf(t, w1)

	// 第二腿：terminal-events 带 cookie → 复用 sid1（响应无 Set-Cookie）
	req := httptest.NewRequest("POST", "/api/system/diagnostics/terminal-events", strings.NewReader(validTerminalEventsJSON(2)))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(ck)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req)
	if w2.Code != http.StatusOK {
		t.Fatalf("terminal-events = %d body=%s", w2.Code, w2.Body.String())
	}
	for _, rck := range w2.Result().Cookies() {
		if rck.Name == DiagSessionCookieName {
			t.Fatalf("reuse must not re-issue Set-Cookie (would clobber the first leg's sid), got %s", rck.Value)
		}
	}

	// 行为级证明：带 ck 导出带双参数 → browser.json 与 terminal-events.json
	// 均 attached 入 zip（若第二腿重铸 sid2，ck 查不到 terminal-events → absent）
	releaseDiagGate()
	req2 := httptest.NewRequest("GET", "/api/system/diagnostics/export?days=1&clientReport=1&terminalEvents=1", nil)
	req2.AddCookie(ck)
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req2)
	files := unzipDiag(t, w3.Body.Bytes())
	browser, ok := files["state/browser.json"]
	if !ok || browser == "" {
		t.Fatal("browser.json must be attached in the same-batch regression")
	}
	te, ok := files["state/terminal-events.json"]
	if !ok || te == "" {
		t.Fatal("terminal-events.json must be attached in the same-batch regression")
	}
	for _, e := range diagManifestEntries(t, files["manifest.json"]) {
		if e.Name == "state/browser.json" && e.Status != "derived" {
			t.Fatalf("browser.json manifest entry = %+v, want derived", e)
		}
		if e.Name == "state/terminal-events.json" && e.Status != "derived" {
			t.Fatalf("terminal-events.json manifest entry = %+v, want derived", e)
		}
	}
	// 导出审计双标记
	sawTerm := false
	for _, ev := range auditEventsForTesting(t) {
		if ev.Action == store.AuditDiagnosticsExport && strings.Contains(ev.Detail, "termEvents=attached") {
			sawTerm = true
		}
	}
	if !sawTerm {
		t.Fatal("export audit must mark termEvents=attached")
	}
}

// 9. 导出关联三态：off（参数不在场无条目）/ absent（无 cookie+reason）/ TTL 过期
func TestTerminalEventsExportStates(t *testing.T) {
	r, _ := terminalEventsTestRouter(t)

	// 参数不在场：无 manifest 条目、zip 无文件（A3 回归同款）
	releaseDiagGate()
	w := postTerminalEventsJSON(t, r, validTerminalEventsJSON(1))
	ck := diagSessionCookieOf(t, w)
	req := httptest.NewRequest("GET", "/api/system/diagnostics/export?days=1", nil)
	req.AddCookie(ck)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req)
	files := unzipDiag(t, w2.Body.Bytes())
	for _, e := range diagManifestEntries(t, files["manifest.json"]) {
		if e.Name == "state/terminal-events.json" {
			t.Fatalf("param absent must NOT produce a terminal-events manifest entry, got %+v", e)
		}
	}
	if _, ok := files["state/terminal-events.json"]; ok {
		t.Fatal("zip must not contain terminal-events.json when param absent")
	}

	// 参数在场无 cookie → absent+reason（fail-closed，导出照常 200）
	releaseDiagGate()
	w3 := doDiag(t, r, "?days=1&terminalEvents=1")
	if w3.Code != http.StatusOK {
		t.Fatalf("export without cookie must still be 200, got %d", w3.Code)
	}
	files = unzipDiag(t, w3.Body.Bytes())
	hit := false
	for _, e := range diagManifestEntries(t, files["manifest.json"]) {
		if e.Name == "state/terminal-events.json" {
			hit = true
			if e.Status != "absent" || e.Reason == "" {
				t.Fatalf("terminal-events entry = %+v, want absent with reason", e)
			}
		}
	}
	if !hit {
		t.Fatal("param present requires an absent manifest entry")
	}

	// TTL 过期：窗口外记录不返回；复用判定对过期 sid 不通过（持过期 cookie
	// 等于无 cookie → 下次 POST 新铸+重设）
	var rep ServerTerminalEventsReport
	if err := json.Unmarshal([]byte(validTerminalEventsJSON(1)), &rep); err != nil {
		t.Fatal(err)
	}
	if err := rep.normalize(time.Now()); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-diagClientReportTTL - time.Minute)
	storeTerminalEvents("sid-expired", rep, old)
	if got := lookupTerminalEvents("sid-expired", time.Now()); got != nil {
		t.Fatal("expired session must not be returned")
	}
	if diagSessionWindowAlive("sid-expired", time.Now()) {
		t.Fatal("expired sid must not pass the reuse gate")
	}
	// 未过期 sid 复用判定通过
	var fresh ServerTerminalEventsReport
	if err := json.Unmarshal([]byte(validTerminalEventsJSON(1)), &fresh); err != nil {
		t.Fatal(err)
	}
	if err := fresh.normalize(time.Now()); err != nil {
		t.Fatal(err)
	}
	storeTerminalEvents("sid-fresh", fresh, time.Now())
	if !diagSessionWindowAlive("sid-fresh", time.Now()) {
		t.Fatal("fresh sid must pass the reuse gate")
	}
}

// 10. 会话窗封顶：terminal-events 与 client-report 共环共享单 session ≤4/全局 ≤8
func TestTerminalEventsStoreCapsSharedRing(t *testing.T) {
	resetClientReportStore()
	now := time.Now()
	var crep ServerClientReport
	if err := json.Unmarshal([]byte(validClientReportJSON(1)), &crep); err != nil {
		t.Fatal(err)
	}
	if err := crep.normalize(now); err != nil {
		t.Fatal(err)
	}
	var trep ServerTerminalEventsReport
	if err := json.Unmarshal([]byte(validTerminalEventsJSON(1)), &trep); err != nil {
		t.Fatal(err)
	}
	if err := trep.normalize(now); err != nil {
		t.Fatal(err)
	}
	// 同 sid 各落一份（同批双 POST 形态）→ 混合环 2 份
	storeClientReport("s-mix", crep, now)
	storeTerminalEvents("s-mix", trep, now)
	if got := lookupClientReport("s-mix", now.Add(time.Minute)); got == nil {
		t.Fatal("client-report leg must survive beside terminal-events in the shared ring")
	}
	if got := lookupTerminalEvents("s-mix", now.Add(time.Minute)); got == nil {
		t.Fatal("terminal-events leg must survive beside client-report in the shared ring")
	}
	// 类型互不误配：只落 terminal-events 的 sid 查不到 client-report
	storeTerminalEvents("s-only", trep, now)
	if got := lookupClientReport("s-only", now.Add(time.Minute)); got != nil {
		t.Fatal("lookupClientReport must not return a terminal-events record")
	}
	// 封顶仍生效（每份记录占一个配额位）
	for i := 0; i < 6; i++ {
		storeTerminalEvents("s-flood", trep, now)
	}
	diagClientReportStore.mu.Lock()
	count := 0
	for _, rec := range diagClientReportStore.ring {
		if rec.sessionID == "s-flood" {
			count++
		}
	}
	diagClientReportStore.mu.Unlock()
	if count > diagClientReportMaxPerSession {
		t.Fatalf("per-session cap = %d, want <= %d", count, diagClientReportMaxPerSession)
	}
}

// 11. 导出脱敏：sessionId 保留模板串（pane 归因），detail 值内 token/路径脱敏，
// JSON 结构不被整段 mask 糊掉
func TestTerminalEventsExportRedacts(t *testing.T) {
	r, _ := terminalEventsTestRouter(t)
	detail := "applied token=s3cret_value at " + filepath.ToSlash(config.DataDir())
	body := fmt.Sprintf(`{"schemaVersion":1,"generatedAt":"2026-12-07T09:00:00Z","events":[{"ts":"2026-12-07T08:59:00Z","kind":"visibilityHeal","sessionId":"pane-abc12345","detail":%q}]}`, detail)
	w := postTerminalEventsJSON(t, r, body)
	if w.Code != http.StatusOK {
		t.Fatalf("POST = %d body=%s", w.Code, w.Body.String())
	}
	ck := diagSessionCookieOf(t, w)
	releaseDiagGate()
	req := httptest.NewRequest("GET", "/api/system/diagnostics/export?days=1&terminalEvents=1", nil)
	req.AddCookie(ck)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req)
	files := unzipDiag(t, w2.Body.Bytes())
	te := files["state/terminal-events.json"]
	if te == "" {
		t.Fatal("terminal-events.json empty")
	}
	if strings.Contains(te, "s3cret_value") {
		t.Fatalf("raw token leaked into terminal-events.json: %s", te)
	}
	if !strings.Contains(te, "$DATA_DIR") {
		t.Fatalf("data dir must be normalized to $DATA_DIR: %s", te)
	}
	// sessionId 原样保留（前端捕获点已模板化的短串不再二次塌缩）
	if !strings.Contains(te, "pane-abc12345") {
		t.Fatalf("template-mangled sessionId must survive verbatim: %s", te)
	}
	var probe map[string]any
	if err := json.Unmarshal([]byte(te), &probe); err != nil {
		t.Fatalf("terminal-events.json is not valid JSON after masking: %v", err)
	}
	// 上传审计只记元数据不记内容
	for _, ev := range auditEventsForTesting(t) {
		if ev.Action == store.AuditDiagnosticsTerminalEvents {
			if strings.Contains(ev.Detail, "s3cret_value") || !strings.Contains(ev.Detail, "events=") {
				t.Fatalf("terminal-events audit must record size/events metadata only: %q", ev.Detail)
			}
		}
	}
}

// 12. 登记断言（autosnap_test.go:628 先例）：probe derived 清单含
// state/terminal-events.json + Notes 声明 CONDITIONAL
func TestTerminalEventsProbeRegistration(t *testing.T) {
	dir := t.TempDir()
	probe, err := diagnostics.Probe(diagnostics.Options{DataDir: dir, Version: "t"})
	if err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, n := range probe.Derived {
		if n == "state/terminal-events.json" {
			listed = true
		}
	}
	if !listed {
		t.Fatal("probeDerivedFiles must register the conditional terminal-events entry")
	}
	noted := false
	for _, n := range probe.Notes {
		if strings.Contains(n, "state/terminal-events.json") && strings.Contains(n, "CONDITIONAL") {
			noted = true
		}
	}
	if !noted {
		t.Fatal("probe notes must declare the conditional entry semantics")
	}
}
