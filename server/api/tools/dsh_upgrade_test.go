package tools

// dsh 版本查询进程内缓存单测（P-20261223-7）：fetchDshVersionsFn 注入替身
//（不打真 npm），覆盖缓存命中 / 过期立即回旧数据 + 后台刷新 / 单飞共享 /
// 刷新失败保留旧数据带 checkError / 无缓存同步现跑 / force 等待新结果 /
// 失效点（安装回退显式失效 + 指纹自失效 + 代次守卫丢弃）与合并 npm view
// 的扁平键、嵌套两形态解析。

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"codecombo/server/filestore"
	"codecombo/server/store"

	"github.com/gin-gonic/gin"
)

var errNpmFake = errors.New("fake npm failure")

// dshVersionsDouble fetchDshVersionsFn 替身：记录调用次数，行为由测试逐例
// 注入（可挂起模拟慢探测——单飞/并发用例用）
type dshVersionsDouble struct {
	mu    sync.Mutex
	calls int
	fn    func(call int) (dshVersionsSnapshot, error)
}

func (d *dshVersionsDouble) call() (dshVersionsSnapshot, error) {
	d.mu.Lock()
	d.calls++
	n := d.calls
	fn := d.fn
	d.mu.Unlock()
	if fn == nil {
		return dshVersionsSnapshot{current: "0.0.0", latest: "0.0.0"}, nil
	}
	return fn(n)
}

func (d *dshVersionsDouble) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

// setupDshVersionsTest 缓存态清零 + fetch 替身注入 + store 隔离（dsh_test.go
// 同款 SetDefault/Cleanup 模式）；替身返回快照带当前指纹（模拟真实探测）
func setupDshVersionsTest(t *testing.T, fn func(call int) (dshVersionsSnapshot, error)) *dshVersionsDouble {
	t.Helper()
	store.SetDefault(store.New(filestore.New(t.TempDir())))
	t.Cleanup(func() { store.SetDefault(nil) })

	dshVersionsMu.Lock()
	dshVersionsState = dshVersionsCacheState{}
	dshVersionsMu.Unlock()
	t.Cleanup(func() {
		dshVersionsMu.Lock()
		dshVersionsState = dshVersionsCacheState{}
		dshVersionsMu.Unlock()
	})

	double := &dshVersionsDouble{fn: fn}
	orig := fetchDshVersionsFn
	fetchDshVersionsFn = double.call
	t.Cleanup(func() { fetchDshVersionsFn = orig })
	return double
}

// requestDshVersions 以测试上下文直调 handler（query 形如 "force=1" 可空）
func requestDshVersions(query string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	target := "/api/tools/dsh/versions"
	if query != "" {
		target += "?" + query
	}
	c.Request = httptest.NewRequest(http.MethodGet, target, nil)
	DshVersions(c)
	return w
}

// dshVersionsTestSnap 构造替身返回的探测快照（指纹落当前探测输入——与真实
// fetchDshVersions 的产出形态一致；fetchedAt 由缓存层统一盖戳）
func dshVersionsTestSnap(t *testing.T, current, latest string) dshVersionsSnapshot {
	t.Helper()
	return dshVersionsSnapshot{
		current:  current,
		latest:   latest,
		versions: []dshVersionInfo{{Version: "0.0.1", Date: "2026-01-01T00:00:00Z"}, {Version: latest, Date: "2026-06-01T00:00:00Z"}},
		detectFP: dshDetectFingerprint(),
	}
}

// seedDshVersionsCache 直接落缓存快照（fetchedAt 相对 now 偏移——正数 = 过去）
func seedDshVersionsCache(snap dshVersionsSnapshot, age time.Duration) {
	snap.fetchedAt = time.Now().Add(-age)
	dshVersionsMu.Lock()
	dshVersionsState.snapshot = snap
	dshVersionsState.lastErr = ""
	dshVersionsMu.Unlock()
}

// waitDshVersionsIdle 等后台刷新收口（refreshing 复位且调用数达期望）
func waitDshVersionsIdle(t *testing.T, double *dshVersionsDouble, wantCalls int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		dshVersionsMu.Lock()
		idle := !dshVersionsState.refreshing
		dshVersionsMu.Unlock()
		if idle && double.count() >= wantCalls {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("后台刷新未在 5s 内收口（refreshing 未复位或调用数 %d < %d）", double.count(), wantCalls)
}

// waitDoubleCalls 等替身被调用达 want 次（后台刷新 goroutine 调度异步——请求
// 返回时 goroutine 可能尚未起跑，Linux 慢调度下立断计数会假 0；单飞由 handler
// 锁内同步置位 refreshing 结构性保证，这里只同步「已起跑」事实）。上限 5s 防 hang
func waitDoubleCalls(t *testing.T, double *dshVersionsDouble, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if double.count() >= want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("替身未在 5s 内被调用达 %d 次（当前 %d）", want, double.count())
}

// decodeDshVersionsResp 解包 {"data": {...}} 应答体
func decodeDshVersionsResp(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应解析失败: %v: %s", err, w.Body.String())
	}
	return body.Data
}

// TestParseNpmViewJSONFlat 合并查询的扁平键形态（npm 11.11.1 实测）：
// {"time": {...}, "dist-tags.latest": "x.y.z"}——dist-tags.latest 是带点单键
func TestParseNpmViewJSONFlat(t *testing.T) {
	out := `{"time":{"0.1.0":"2026-01-02T00:00:00.000Z","0.2.0":"2026-02-01T00:00:00.000Z",
		"0.1.5":"2026-01-15T00:00:00.000Z","created":"2026-01-01T00:00:00.000Z","modified":"2026-02-02T00:00:00.000Z"},
		"dist-tags.latest":"0.2.0"}`
	versions, latest := parseNpmViewJSON(out)
	if latest != "0.2.0" {
		t.Fatalf("latest = %q, want 0.2.0", latest)
	}
	if len(versions) != 3 {
		t.Fatalf("versions = %d 条, want 3（created/modified 剔除）: %+v", len(versions), versions)
	}
	// 发布时间升序 + 元数据键不入列
	want := []string{"0.1.0", "0.1.5", "0.2.0"}
	for i, v := range versions {
		if v.Version != want[i] {
			t.Errorf("versions[%d] = %s, want %s", i, v.Version, want[i])
		}
	}
}

// TestParseNpmViewJSONNested 嵌套形态容错：{"time": ..., "dist-tags": {"latest": ...}}
func TestParseNpmViewJSONNested(t *testing.T) {
	out := `{"time":{"0.1.0":"2026-01-02T00:00:00.000Z"},"dist-tags":{"latest":"0.1.0","next":"0.2.0-rc.1"}}`
	versions, latest := parseNpmViewJSON(out)
	if latest != "0.1.0" {
		t.Fatalf("latest = %q, want 0.1.0", latest)
	}
	if len(versions) != 1 || versions[0].Version != "0.1.0" {
		t.Fatalf("versions = %+v, want 单条 0.1.0", versions)
	}
}

// TestParseNpmViewJSONBroken 解析不出 time/latest 返回零值（调用方按探测失败处理，
// 不把空结论当真）
func TestParseNpmViewJSONBroken(t *testing.T) {
	if v, l := parseNpmViewJSON("npm err! not json"); v != nil || l != "" {
		t.Fatalf("非 JSON 输入应得零值, got (%v, %q)", v, l)
	}
	// time 解析成功但 latest 缺失：latest 置空 → 调用方按探测失败处理
	if _, l := parseNpmViewJSON(`{"time":{"0.1.0":"2026-01-02T00:00:00Z"}}`); l != "" {
		t.Fatalf("缺 latest 应得 latest 空, got %q", l)
	}
}

// TestDshVersionsCacheHit 新鲜期内直接应答缓存：不触发探测，fetchedAt 随响应
func TestDshVersionsCacheHit(t *testing.T) {
	double := setupDshVersionsTest(t, nil)
	seedDshVersionsCache(dshVersionsTestSnap(t, "0.1.0", "0.2.0"), 1*time.Hour)

	w := requestDshVersions("")
	d := decodeDshVersionsResp(t, w)
	if double.count() != 0 {
		t.Fatalf("新鲜期内不应现跑, fetch calls = %d", double.count())
	}
	if d["current"] != "0.1.0" || d["latest"] != "0.2.0" {
		t.Fatalf("缓存数据未按原样应答: %v", d)
	}
	if _, ok := d["stale"]; ok {
		t.Fatalf("新鲜应答不应带 stale: %v", d)
	}
	fa, ok := d["fetchedAt"].(float64)
	if !ok || fa <= 0 {
		t.Fatalf("fetchedAt 缺失或非法: %v", d["fetchedAt"])
	}
}

// TestDshVersionsStaleServeThenRefresh 过期：立即回旧数据（stale:true）+ 后台
// 刷新落地后下一次应答换新数据（且不再带 stale）
func TestDshVersionsStaleServeThenRefresh(t *testing.T) {
	double := setupDshVersionsTest(t, func(call int) (dshVersionsSnapshot, error) {
		return dshVersionsTestSnap(t, "0.9.9", "1.0.0"), nil
	})
	seedDshVersionsCache(dshVersionsTestSnap(t, "0.1.0", "0.2.0"), dshVersionsCacheTTL+time.Minute)

	w := requestDshVersions("")
	d := decodeDshVersionsResp(t, w)
	if d["stale"] != true || d["current"] != "0.1.0" {
		t.Fatalf("过期应答应立即回旧数据 + stale:true: %v", d)
	}
	waitDshVersionsIdle(t, double, 1)

	w2 := requestDshVersions("")
	d2 := decodeDshVersionsResp(t, w2)
	if _, stale := d2["stale"]; stale {
		t.Fatalf("刷新落地后不应再带 stale: %v", d2)
	}
	if d2["current"] != "0.9.9" || d2["latest"] != "1.0.0" {
		t.Fatalf("刷新结果未落地: %v", d2)
	}
}

// TestDshVersionsStaleSingleflight 并发过期请求共享同一次后台刷新（单飞）：
// 探测替身挂起期间再来的请求同样立即回旧数据，不叠加探测
func TestDshVersionsStaleSingleflight(t *testing.T) {
	release := make(chan struct{})
	double := setupDshVersionsTest(t, func(call int) (dshVersionsSnapshot, error) {
		<-release // 挂起：模拟慢 npm
		return dshVersionsTestSnap(t, "0.9.9", "1.0.0"), nil
	})
	seedDshVersionsCache(dshVersionsTestSnap(t, "0.1.0", "0.2.0"), dshVersionsCacheTTL+time.Minute)

	w := requestDshVersions("")
	d := decodeDshVersionsResp(t, w)
	if d["stale"] != true {
		t.Fatalf("首个过期请求应回旧数据: %v", d)
	}
	// 同步等替身真正被调用（goroutine 调度异步）：此刻它已挂起在 <-release，
	// 「挂起期间的并发请求」语义才成立
	waitDoubleCalls(t, double, 1)
	// 探测挂起期间的并发请求：仍回旧数据、不再拉起第二次探测
	w2 := requestDshVersions("")
	d2 := decodeDshVersionsResp(t, w2)
	if d2["stale"] != true || d2["current"] != "0.1.0" {
		t.Fatalf("并发过期请求应共享同一刷新（回旧数据）: %v", d2)
	}
	if n := double.count(); n != 1 {
		t.Fatalf("单飞失效: fetch calls = %d, want 1", n)
	}
	close(release)
	waitDshVersionsIdle(t, double, 1)
}

// TestDshVersionsRefreshFailureKeepsOld 后台刷新失败：保留旧数据并在下一次
// 应答带 checkError；随后请求会再次尝试刷新（refreshing 已复位）
func TestDshVersionsRefreshFailureKeepsOld(t *testing.T) {
	double := setupDshVersionsTest(t, func(call int) (dshVersionsSnapshot, error) {
		return dshVersionsSnapshot{}, errNpmFake
	})
	seedDshVersionsCache(dshVersionsTestSnap(t, "0.1.0", "0.2.0"), dshVersionsCacheTTL+time.Minute)

	w := requestDshVersions("")
	d := decodeDshVersionsResp(t, w)
	if d["stale"] != true || d["current"] != "0.1.0" {
		t.Fatalf("刷新失败应保留旧数据: %v", d)
	}
	waitDshVersionsIdle(t, double, 1)

	w2 := requestDshVersions("")
	d2 := decodeDshVersionsResp(t, w2)
	if ce, ok := d2["checkError"].(string); !ok || ce == "" {
		t.Fatalf("刷新失败后的应答应带 checkError: %v", d2)
	}
	if d2["current"] != "0.1.0" {
		t.Fatalf("旧数据应继续保留: %v", d2)
	}
	waitDshVersionsIdle(t, double, 2) // 第二次请求又拉起了一轮刷新：收口再交还替身
}

// TestDshVersionsNoCacheSyncRun 从未成功过：同步现跑（无缓存旧行为），失败 502
func TestDshVersionsNoCacheSyncRun(t *testing.T) {
	double := setupDshVersionsTest(t, func(call int) (dshVersionsSnapshot, error) {
		return dshVersionsSnapshot{}, errNpmFake
	})
	w := requestDshVersions("")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("无缓存且探测失败应 502, got %d: %s", w.Code, w.Body.String())
	}
	if double.count() != 1 {
		t.Fatalf("应同步现跑一次, calls = %d", double.count())
	}

	// 成功路径：无缓存同步现跑 → 应答无 stale、数据落地
	double.fn = func(call int) (dshVersionsSnapshot, error) {
		return dshVersionsTestSnap(t, "0.3.0", "0.3.0"), nil
	}
	d := decodeDshVersionsResp(t, requestDshVersions(""))
	if _, stale := d["stale"]; stale || d["current"] != "0.3.0" {
		t.Fatalf("同步现跑应答异常: %v", d)
	}
	// 数据已入缓存：第二次请求不再现跑
	requestDshVersions("")
	if n := double.count(); n != 2 {
		t.Fatalf("第二次请求应命中缓存, calls = %d, want 2", n)
	}
}

// TestDshVersionsForceWaitsFresh ?force=1：跳过缓存同步现跑（等待新鲜结果，
// 不回落旧数据），探测失败即使有缓存也 502
func TestDshVersionsForceWaitsFresh(t *testing.T) {
	calls := 0
	double := setupDshVersionsTest(t, func(call int) (dshVersionsSnapshot, error) {
		calls++
		return dshVersionsTestSnap(t, "9.9.9", "9.9.9"), nil
	})
	seedDshVersionsCache(dshVersionsTestSnap(t, "0.1.0", "0.2.0"), 0) // 新鲜缓存

	d := decodeDshVersionsResp(t, requestDshVersions("force=1"))
	if d["current"] != "9.9.9" {
		t.Fatalf("force 应等待新结果而非回缓存: %v", d)
	}
	if _, stale := d["stale"]; stale {
		t.Fatalf("force 应答不应带 stale: %v", d)
	}
	if n := double.count(); n != 1 {
		t.Fatalf("force 应现跑一次, calls = %d", n)
	}
	// force 结果入缓存：随后的普通请求命中（不再现跑）
	requestDshVersions("")
	if n := double.count(); n != 1 {
		t.Fatalf("force 后普通请求应命中缓存, calls = %d", n)
	}

	// force + 探测失败：不回落旧数据，502
	double.fn = func(call int) (dshVersionsSnapshot, error) {
		return dshVersionsSnapshot{}, errNpmFake
	}
	if w := requestDshVersions("force=1"); w.Code != http.StatusBadGateway {
		t.Fatalf("force 探测失败应 502（不回落旧数据）, got %d", w.Code)
	}
}

// TestDshVersionsFingerprintInvalidation npm 命令/启动命令设置变更：指纹漂移
// 即缓存自失效——下一次请求同步现跑（设置面板与导入同步等一切变更路径覆盖）
func TestDshVersionsFingerprintInvalidation(t *testing.T) {
	double := setupDshVersionsTest(t, func(call int) (dshVersionsSnapshot, error) {
		return dshVersionsTestSnap(t, "5.5.5", "5.5.5"), nil
	})
	snap := dshVersionsTestSnap(t, "0.1.0", "0.2.0")
	snap.detectFP = "npm-old\x00dsh web --no-open" // 模拟设置变更前的指纹
	seedDshVersionsCache(snap, 0)

	d := decodeDshVersionsResp(t, requestDshVersions(""))
	if d["current"] != "5.5.5" {
		t.Fatalf("指纹漂移应自失效并同步现跑: %v", d)
	}
	if n := double.count(); n != 1 {
		t.Fatalf("指纹漂移后应现跑一次, calls = %d", n)
	}
}

// TestDshVersionsInstallInvalidation 升级安装/回退重装成功路径的显式失效：
// 缓存清零 + 代次 +1，下一次请求同步现跑
func TestDshVersionsInstallInvalidation(t *testing.T) {
	double := setupDshVersionsTest(t, func(call int) (dshVersionsSnapshot, error) {
		return dshVersionsTestSnap(t, "7.7.7", "7.7.7"), nil
	})
	seedDshVersionsCache(dshVersionsTestSnap(t, "0.1.0", "0.2.0"), 0)

	invalidateDshVersionsCache()
	d := decodeDshVersionsResp(t, requestDshVersions(""))
	if d["current"] != "7.7.7" {
		t.Fatalf("失效后应同步现跑而非回旧 current: %v", d)
	}
	if n := double.count(); n != 1 {
		t.Fatalf("失效后应现跑一次, calls = %d", n)
	}
}

// TestDshVersionsGenerationGuard 代次守卫：失效后在飞的后台刷新不得覆盖空缓存
//（安装中途落地的旧探测结果按代次丢弃——只应答不落缓存）
func TestDshVersionsGenerationGuard(t *testing.T) {
	release := make(chan struct{})
	double := setupDshVersionsTest(t, func(call int) (dshVersionsSnapshot, error) {
		<-release
		return dshVersionsTestSnap(t, "stale-9.9", "stale-9.9"), nil
	})
	seedDshVersionsCache(dshVersionsTestSnap(t, "0.1.0", "0.2.0"), dshVersionsCacheTTL+time.Minute)

	// 拉起后台刷新（挂起中），随后模拟升级安装失效
	requestDshVersions("")
	invalidateDshVersionsCache()
	close(release)
	waitDshVersionsIdle(t, double, 1)

	// 刷新结果被代次丢弃：缓存仍为空（fetchedAt 零值），下一次请求同步现跑
	double.fn = func(call int) (dshVersionsSnapshot, error) {
		return dshVersionsTestSnap(t, "fresh-8.8", "fresh-8.8"), nil
	}
	d := decodeDshVersionsResp(t, requestDshVersions(""))
	if d["current"] != "fresh-8.8" {
		t.Fatalf("失效后应同步现跑拿新值, 在飞刷新疑似覆盖了空缓存: %v", d)
	}
	dshVersionsMu.Lock()
	fetchedAt := dshVersionsState.snapshot.fetchedAt
	dshVersionsMu.Unlock()
	if fetchedAt.IsZero() {
		t.Fatalf("同步现跑结果应已入缓存")
	}
}
