package system

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"codecombo/server/diagnostics"
	"codecombo/server/filestore"
	"codecombo/server/store"
)

// 诊断包端点（P-20261122-10）：探针形状 / zip 产物 / 单飞与冷却闸门。
// 采集器语义由 server/diagnostics 单测覆盖，这里只守 HTTP 契约面。

func diagTestRouter(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	t.Setenv("CC_DATA_DIR", dir)
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format("2006-01-02")
	if err := os.WriteFile(filepath.Join(dir, "logs", "codecombo-"+today+".log"),
		[]byte("time="+time.Now().Format(time.RFC3339)+" level=ERROR msg=\"update: failed\" token=leak\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ds := filestore.New(t.TempDir())
	store.SetDefault(store.New(ds))
	t.Cleanup(func() { store.SetDefault(nil) })

	// 闸门是进程级全局：每个用例从干净态起（避免用例间顺序依赖）
	diagExportState.mu.Lock()
	diagExportState.running = false
	diagExportState.startedAt = time.Time{}
	diagExportState.lastRun = diagLastRun{}
	diagExportState.hasLast = false
	diagExportState.mu.Unlock()
	t.Cleanup(func() {
		diagExportState.mu.Lock()
		diagExportState.running = false
		diagExportState.startedAt = time.Time{}
		diagExportState.lastRun = diagLastRun{}
		diagExportState.hasLast = false
		diagExportState.mu.Unlock()
	})

	r := gin.New()
	r.GET("/api/system/diagnostics/export", DiagnosticsExport)
	r.GET("/api/system/diagnostics/export/status", DiagnosticsExportStatus)
	return r, dir
}

func doDiagStatus(t *testing.T, r *gin.Engine) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/system/diagnostics/export/status", nil)
	r.ServeHTTP(w, req)
	return w
}

func doDiag(t *testing.T, r *gin.Engine, query string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/system/diagnostics/export"+query, nil)
	r.ServeHTTP(w, req)
	return w
}

// 探针：200 + data.files/totals/limits，不产 zip
func TestDiagnosticsProbe(t *testing.T) {
	r, _ := diagTestRouter(t)
	w := doDiag(t, r, "?probe=1&days=3")
	if w.Code != http.StatusOK {
		t.Fatalf("probe status = %d body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("probe content-type = %q", ct)
	}
	var body struct {
		Data struct {
			Files  []map[string]any `json:"files"`
			Totals struct {
				PackedFiles   int   `json:"packedFiles"`
				IncludedBytes int64 `json:"includedBytes"`
			} `json:"totals"`
			Limits struct {
				RawBudgetBytes int64 `json:"rawBudgetBytes"`
				ZipCapBytes    int64 `json:"zipCapBytes"`
			} `json:"limits"`
			Derived []string `json:"derivedFiles"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("probe json: %v (%s)", err, w.Body.String())
	}
	if len(body.Data.Files) == 0 || body.Data.Totals.PackedFiles == 0 {
		t.Fatalf("probe empty: %+v", body.Data)
	}
	if body.Data.Limits.ZipCapBytes != 64<<20 || body.Data.Limits.RawBudgetBytes != 96<<20 {
		t.Fatalf("probe limits = %+v", body.Data.Limits)
	}
	if len(body.Data.Derived) == 0 {
		t.Fatal("probe must list derived files")
	}
}

// 导出：200 + application/zip + 附件头；包内含 manifest/errors 且敏感值已遮蔽
func TestDiagnosticsExportZip(t *testing.T) {
	r, _ := diagTestRouter(t)
	w := doDiag(t, r, "?days=3")
	if w.Code != http.StatusOK {
		t.Fatalf("export status = %d body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("content-type = %q, want application/zip", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "codecombo-diagnostics-") {
		t.Fatalf("content-disposition = %q", cd)
	}
	raw := w.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("response is not a valid zip: %v", err)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		files[f.Name] = string(b)
	}
	if _, ok := files["manifest.json"]; !ok {
		t.Fatalf("manifest.json missing from zip (have %v)", keysOf(files))
	}
	errs := files["errors.txt"]
	if !strings.Contains(errs, "update: failed") {
		t.Fatalf("errors.txt missing ERROR line: %q", errs)
	}
	if strings.Contains(errs, "token=leak") {
		t.Fatal("sensitive token leaked through the export endpoint")
	}
	// state 面：selfcheck/update-status 都应有内容（服务形态注入）
	if !strings.Contains(files["state/selfcheck.json"], "version") {
		t.Fatalf("selfcheck.json unexpected: %q", files["state/selfcheck.json"])
	}
	if !strings.Contains(files["state/update-status.json"], "status") {
		t.Fatalf("update-status.json unexpected: %q", files["state/update-status.json"])
	}
	// S2b：存储统计与终端会话摘要（数量/状态，不含会话明细）
	if _, ok := files["state/storage.json"]; !ok {
		t.Fatalf("state/storage.json missing from zip (have %v)", keysOf(files))
	}
	runtimeJSON := files["state/runtime.json"]
	if !strings.Contains(runtimeJSON, "terminalSessions") || !strings.Contains(runtimeJSON, "\"total\"") {
		t.Fatalf("runtime.json terminalSessions block unexpected: %q", runtimeJSON)
	}
	if strings.Contains(runtimeJSON, "\"id\":") {
		t.Fatalf("terminal summary must not carry session ids: %q", runtimeJSON)
	}
}

// 闸门：30s 冷却（第二次立即 429 + Retry-After）；在途单飞 409
func TestDiagnosticsExportGates(t *testing.T) {
	r, _ := diagTestRouter(t)
	if w := doDiag(t, r, ""); w.Code != http.StatusOK {
		t.Fatalf("first export = %d", w.Code)
	}
	second := doDiag(t, r, "")
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second export = %d, want 429 (cooldown)", second.Code)
	}
	if second.Header().Get("Retry-After") == "" {
		t.Fatal("429 must carry Retry-After")
	}
	var body map[string]any
	if err := json.Unmarshal(second.Body.Bytes(), &body); err != nil {
		t.Fatalf("cooldown body: %v", err)
	}
	if body["err"] != "cooldown" {
		t.Fatalf("cooldown err = %v", body["err"])
	}

	// 单飞：绕过冷却窗直接置 running
	diagExportState.mu.Lock()
	diagExportState.running = true
	diagExportState.startedAt = time.Time{}
	diagExportState.mu.Unlock()
	busy := doDiag(t, r, "")
	if busy.Code != http.StatusConflict {
		t.Fatalf("in-flight export = %d, want 409", busy.Code)
	}
	if !strings.Contains(busy.Body.String(), "single-flight") {
		t.Fatalf("409 body must explain single-flight: %s", busy.Body.String())
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// 终端会话摘要（S2b⑥）：只出计数/状态，绝不含会话 id/名称/路径/输出
func TestDiagTerminalSessionsShape(t *testing.T) {
	got := diagTerminalSessions()
	for _, k := range []string{
		"total", "max", "byKind", "byOrigin", "byBackend",
		"oscRunning", "oscIdle", "probeRunning", "probeIdle", "probeUnknown", "note",
	} {
		if _, ok := got[k]; !ok {
			t.Fatalf("terminal summary missing key %q: %v", k, got)
		}
	}
	for _, forbidden := range []string{"id", "name", "path", "output", "sessions"} {
		if _, ok := got[forbidden]; ok {
			t.Fatalf("terminal summary must not carry %q: %v", forbidden, got)
		}
	}
	if total, ok := got["total"].(int); !ok || total < 0 {
		t.Fatalf("terminal summary total = %v", got["total"])
	}
	if max, ok := got["max"].(int); !ok || max <= 0 {
		t.Fatalf("terminal summary max = %v (MaxSessions default must be positive)", got["max"])
	}
}

// 慢投影有界（P-20261223-2 S1/S2）：注入睡眠 8s 的投影（超过单项上限 5s），
// 导出仍在预算内 200；runtime.json 该段为显式 skipped 占位且 notes 含超时项、
// 投影值不漏包；单飞闸已释放且 lastRun 记账为成功结局；collection-report 含
// runtime:<name> 探针行（status=timeout）——「预算被谁吃了」在报告可查
func TestDiagnosticsExportSlowProjectionBounded(t *testing.T) {
	r, _ := diagTestRouter(t)
	orig := diagProjectionsFor
	diagProjectionsFor = func() []diagProjection {
		return append(orig(), diagProjection{
			name: "stuckProjection",
			run: func() (any, error) {
				time.Sleep(8 * time.Second) // 单项上限 5s → 截止放弃（goroutine 泄漏到睡醒，既有残余风险）
				return map[string]any{"leaked": true}, nil
			},
			assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.Ingress = v },
		})
	}
	t.Cleanup(func() { diagProjectionsFor = orig })

	start := time.Now()
	w := doDiag(t, r, "?days=1")
	elapsed := time.Since(start)
	if w.Code != http.StatusOK {
		t.Fatalf("export with slow projection = %d body=%s", w.Code, w.Body.String())
	}
	if elapsed >= diagExportBudget {
		t.Fatalf("export took %s, must stay within budget %s (gate must not be held past it)", elapsed, diagExportBudget)
	}
	raw := w.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("response is not a valid zip: %v", err)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		files[f.Name] = string(b)
	}
	runtimeJSON := files["state/runtime.json"]
	if !strings.Contains(runtimeJSON, `"stuckProjection"`) {
		t.Fatalf("runtime.json must carry a placeholder key for the timed-out projection (was silently omitted before): %s", runtimeJSON)
	}
	if !strings.Contains(runtimeJSON, `"skipped"`) || !strings.Contains(runtimeJSON, "projection timed out after") {
		t.Fatalf("timed-out projection placeholder must be skipped + reason with duration: %s", runtimeJSON)
	}
	if !strings.Contains(runtimeJSON, "stuckProjection projection timed out and was skipped for this export") {
		t.Fatalf("runtime.json notes must mention the timed-out projection: %s", runtimeJSON)
	}
	if strings.Contains(runtimeJSON, `"leaked":true`) {
		t.Fatalf("timed-out projection value must not leak into runtime.json: %s", runtimeJSON)
	}
	report := files["state/collection-report.json"]
	if !strings.Contains(report, `"runtime:stuckProjection"`) {
		t.Fatalf("collection-report must carry runtime:<name> probe rows (S2 pipeline closed): %s", report)
	}
	if !strings.Contains(report, `"status": "timeout"`) {
		t.Fatalf("runtime probe row for the slow projection must be status=timeout: %s", report)
	}
	// 单飞闸已释放 + 结局记账为成功（errCode 空、字节>0）
	diagExportState.mu.Lock()
	running := diagExportState.running
	hasLast := diagExportState.hasLast
	last := diagExportState.lastRun
	diagExportState.mu.Unlock()
	if running {
		t.Fatal("single-flight gate must be released after the export completes")
	}
	if !hasLast || last.ErrCode != "" || last.Bytes == 0 || last.StartedAt == "" || last.DurationMS <= 0 {
		t.Fatalf("lastRun must record the successful run: %+v (hasLast=%v)", last, hasLast)
	}
}

// 导出状态端点（P-20261223-2 S3）：形状 + 三个状态面——干净态无 lastRun、
// 单飞期间 running=true、完结后 lastRun 记账 + 冷却余量
func TestDiagnosticsExportStatusShape(t *testing.T) {
	r, _ := diagTestRouter(t)

	// 干净态：running=false、无 startedAt、无 lastRun
	w := doDiagStatus(t, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("status Cache-Control = %q, want no-store", cc)
	}
	var body struct {
		Data struct {
			Running             bool   `json:"running"`
			StartedAt           string `json:"startedAt"`
			ElapsedMS           int64  `json:"elapsedMs"`
			CooldownRemainingMS int64  `json:"cooldownRemainingMs"`
			LastRun             *struct {
				StartedAt  string `json:"startedAt"`
				DurationMS int64  `json:"durationMs"`
				Bytes      int64  `json:"bytes"`
				Entries    int    `json:"entries"`
				ErrCode    string `json:"errCode"`
				ErrMsg     string `json:"errMsg"`
			} `json:"lastRun"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("status json: %v (%s)", err, w.Body.String())
	}
	if body.Data.Running || body.Data.LastRun != nil || body.Data.StartedAt != "" {
		t.Fatalf("clean state must be idle without lastRun: %+v", body.Data)
	}

	// 单飞期间：running=true + startedAt/elapsedMs；冷却余量不报（运行中是 409-busy 不走冷却）
	now := time.Now()
	diagExportState.mu.Lock()
	diagExportState.running = true
	diagExportState.startedAt = now.Add(-2 * time.Second)
	diagExportState.mu.Unlock()
	w = doDiagStatus(t, r)
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("busy status json: %v (%s)", err, w.Body.String())
	}
	if !body.Data.Running {
		t.Fatalf("running gate must report running=true: %+v", body.Data)
	}
	if body.Data.ElapsedMS < 1000 || body.Data.ElapsedMS > 60_000 {
		t.Fatalf("elapsedMs = %d, want ~2000", body.Data.ElapsedMS)
	}
	if _, err := time.Parse(time.RFC3339, body.Data.StartedAt); err != nil {
		t.Fatalf("startedAt must be RFC3339: %q (%v)", body.Data.StartedAt, err)
	}
	if body.Data.CooldownRemainingMS != 0 {
		t.Fatalf("cooldown must not be reported while running (busy wins): %d", body.Data.CooldownRemainingMS)
	}

	// 完结后：lastRun 记账（真实导出驱动）+ 冷却余量 > 0（startedAt 基准，既有语义）
	diagExportState.mu.Lock()
	diagExportState.running = false
	diagExportState.startedAt = time.Time{}
	diagExportState.mu.Unlock()
	if w := doDiag(t, r, "?days=1"); w.Code != http.StatusOK {
		t.Fatalf("export = %d body=%s", w.Code, w.Body.String())
	}
	w = doDiagStatus(t, r)
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("post-run status json: %v (%s)", err, w.Body.String())
	}
	if body.Data.Running {
		t.Fatalf("idle after completion: %+v", body.Data)
	}
	if body.Data.LastRun == nil {
		t.Fatalf("lastRun must be present after a completed export: %+v", body.Data)
	}
	last := body.Data.LastRun
	if last.ErrCode != "" || last.Bytes == 0 || last.Entries == 0 || last.DurationMS <= 0 || last.StartedAt == "" {
		t.Fatalf("successful lastRun must carry bytes/entries/duration without errCode: %+v", last)
	}
	if body.Data.CooldownRemainingMS <= 0 || body.Data.CooldownRemainingMS > int64(diagCooldown.Milliseconds()) {
		t.Fatalf("cooldownRemainingMs = %d, want (0, %d] right after a run", body.Data.CooldownRemainingMS, diagCooldown.Milliseconds())
	}
}
