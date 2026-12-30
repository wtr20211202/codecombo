package system

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"codecombo/server/config"
	"codecombo/server/filestore"
	"codecombo/server/store"
)

// ── 批量探测单飞 + 限时返回 + 失联退避（P-20261223-5 S1/S2）──
// 覆盖：限时窗口内未完成实例带 pending（状态回上次已知而非臆造 offline）、
// 健康实例不被慢邻居拖红、并发调用共享一轮（单飞）、失效代际否决在途轮写缓存、
// 连续 offline 的退避跳过与手动检查成功清零。

// batchRouter 装配 store + check-batch 路由的最小引擎（fleetRouter 同款装配）
func batchRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("CC_DATA_DIR", t.TempDir())
	store.SetDefault(store.New(filestore.New(t.TempDir())))
	t.Cleanup(func() { store.SetDefault(nil) })

	r := gin.New()
	r.POST("/api/instances/check-batch", CheckAllInstances)
	return r
}

// batchInstance 注册一个远程实例（NewRemote 只构建不落盘，落盘走 Save）
func batchInstance(t *testing.T, name, url string) config.InstanceConfig {
	t.Helper()
	inst := store.Get().Instance.NewRemote(name, url, "")
	if err := store.Get().Instance.Save(inst); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Get().Instance.Delete(inst.ID) })
	return inst
}

// batchDo 发请求并解出批量结果（整轮与限时路径同一条端点）
func batchDo(t *testing.T, r *gin.Engine) (int, []checkResult) {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/instances/check-batch", nil))
	var resp struct {
		Data []checkResult `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response not batch envelope: %v body=%s", err, w.Body.String())
	}
	return w.Code, resp.Data
}

// countedSlowPeer 统计探测命中次数、且 /api/settings 延迟回本应用格式的活实例
//（单飞与限时窗口的观察面）。release 关闭即恢复——测试收尾兜底防挂死连接
func countedSlowPeer(t *testing.T, version string, delay time.Duration) (string, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		select {
		case <-release:
		case <-time.After(delay):
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":{"version":%q}}`, version)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &hits
}

// batchWaitIdle 等在途轮收尾（测试间隔离：后台轮不得跨测试存活）
func batchWaitIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		checkAllCacheMu.Lock()
		busy := checkAllInFlight
		checkAllCacheMu.Unlock()
		if !busy {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("check-all round still in flight after 15s")
}

// batchReset 清批量探测全局态（缓存 + 在途标记 + 退避计数按 ID 清理），测试隔离用
func batchReset(t *testing.T, ids ...string) {
	t.Helper()
	batchWaitIdle(t)
	invalidateCheckAllCache()
	offlineFailMu.Lock()
	for _, id := range ids {
		delete(offlineFailCount, id)
		delete(offlineLastProbe, id)
	}
	offlineFailMu.Unlock()
}

func batchRowsByID(rows []checkResult) map[string]checkResult {
	m := make(map[string]checkResult, len(rows))
	for _, row := range rows {
		m[row.ID] = row
	}
	return m
}

func TestCheckAllInstances_LimitedReturnWithPending(t *testing.T) {
	r := batchRouter(t)
	healthURL, healthHits := countedSlowPeer(t, "0.0.1", 0)
	slowURL, _ := countedSlowPeer(t, "0.0.1", 4*time.Second) // 探测 4s：> 限时窗 3s、< 客户端 5s 超时
	h := batchInstance(t, "health", healthURL)
	s := batchInstance(t, "slow", slowURL)
	batchReset(t, h.ID, s.ID)
	defer batchReset(t, h.ID, s.ID)

	// 限时窗口内应答：健康实例已探完（真状态，不得被慢邻居拖成 offline），
	// 慢实例未完成 → 上次已知（unknown，服务重启首屏无记录）+ pending
	start := time.Now()
	code, rows := batchDo(t, r)
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("limited response took %v, want <= ~3s", elapsed)
	}
	byID := batchRowsByID(rows)
	if hp := byID[h.ID]; hp.Status != "online" || hp.Pending || hp.Version != "0.0.1" {
		t.Fatalf("health instance not finalized in window: %+v", hp)
	}
	if sp := byID[s.ID]; !sp.Pending {
		t.Fatalf("slow instance must carry pending in window: %+v", sp)
	} else if sp.Status == "offline" {
		t.Fatalf("unprobed instance must not be marked offline (would fake-red healthy fleet on restart): %+v", sp)
	}

	// 后台轮收尾：再查拿到完整结果，慢实例不再 pending；限时窗口内两个结果
	// 来自同一轮探测——健康实例只被探一次
	batchWaitIdle(t)
	code, rows = batchDo(t, r)
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	byID = batchRowsByID(rows)
	if sp := byID[s.ID]; sp.Pending || sp.Status != "online" {
		t.Fatalf("slow instance not finalized after round end: %+v", sp)
	}
	if n := healthHits.Load(); n != 1 {
		t.Fatalf("health peer probed %d times, want 1", n)
	}
}

func TestCheckAllInstances_SingleFlightSharesRound(t *testing.T) {
	r := batchRouter(t)
	url, hits := countedSlowPeer(t, "0.0.1", 300*time.Millisecond)
	inst := batchInstance(t, "shared", url)
	batchReset(t, inst.ID)
	defer batchReset(t, inst.ID)

	// 三个并发调用共享同一轮：无单飞时各跑一轮 = 3 次探测，单飞 = 1 次
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			time.Sleep(time.Duration(idx) * 30 * time.Millisecond) // 错峰并发到
			code, _ := batchDo(t, r)
			if code != http.StatusOK {
				t.Errorf("caller %d status = %d", idx, code)
			}
		}(i)
	}
	wg.Wait()
	batchWaitIdle(t)
	if n := hits.Load(); n != 1 {
		t.Fatalf("peer probed %d times across 3 concurrent callers, want 1 (single-flight)", n)
	}
}

func TestCheckAllInstances_InvalidateGenerationVetoesCacheWrite(t *testing.T) {
	r := batchRouter(t)
	url, hits := countedSlowPeer(t, "0.0.1", 200*time.Millisecond)
	inst := batchInstance(t, "gen", url)
	batchReset(t, inst.ID)
	defer batchReset(t, inst.ID)

	// 第一轮在途时失效（模拟实例增删改/手动检查迁移 URL）：代际核对否决本轮
	// 写缓存——下一调用重新探测而非复用旧快照
	go func() {
		time.Sleep(50 * time.Millisecond) // 探测端 200ms 完成前插入
		invalidateCheckAllCache()
	}()
	code, _ := batchDo(t, r)
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	batchWaitIdle(t)
	code, rows := batchDo(t, r)
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if n := hits.Load(); n < 2 {
		t.Fatalf("post-invalidation call must re-probe (gen vetoed cache write), hits = %d", n)
	}
	if rows := batchRowsByID(rows); rows[inst.ID].Status != "online" {
		t.Fatalf("re-probe response stale: %+v", rows)
	}
}

func TestCheckAllInstances_OfflineBackoffSkipsProbe(t *testing.T) {
	r := batchRouter(t)
	// 死端口：连接拒绝瞬时失败（不占 5s 超时），三轮计满退避
	closed := fmt.Sprintf("http://127.0.0.1:%d", closedPort(t))
	dead := batchInstance(t, "dead", closed)
	aliveURL, aliveHits := countedSlowPeer(t, "0.0.1", 0)
	alive := batchInstance(t, "alive", aliveURL)
	batchReset(t, dead.ID, alive.ID)
	defer batchReset(t, dead.ID, alive.ID)

	for i := 0; i < offlineBackoffThreshold; i++ {
		batchWaitIdle(t)
		invalidateCheckAllCache() // 每轮强制重新探测（绕过 30s 缓存窗）
		code, _ := batchDo(t, r)
		if code != http.StatusOK {
			t.Fatalf("round %d status = %d", i, code)
		}
	}
	batchWaitIdle(t)
	offlineFailMu.Lock()
	streak := offlineFailCount[dead.ID]
	offlineFailMu.Unlock()
	if streak != offlineBackoffThreshold {
		t.Fatalf("offline streak = %d, want %d", streak, offlineBackoffThreshold)
	}
	if !offlineBackoffGate(dead.ID) {
		t.Fatal("backoff gate must engage after threshold consecutive failures")
	}

	// 退避窗内的轮：死实例跳过探测（应答回上次已知 offline、无 pending），
	// 活实例照常探测；死实例的退避锚不被跳过的轮次刷新
	offlineFailMu.Lock()
	anchorBefore := offlineLastProbe[dead.ID]
	offlineFailMu.Unlock()
	invalidateCheckAllCache()
	code, rows := batchDo(t, r)
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	batchWaitIdle(t)
	byID := batchRowsByID(rows)
	if dp := byID[dead.ID]; dp.Status != "offline" || dp.Pending {
		t.Fatalf("backed-off instance must answer last-known offline without pending: %+v", dp)
	}
	if ap := byID[alive.ID]; ap.Status != "online" {
		t.Fatalf("healthy instance still probed during neighbor backoff: %+v", ap)
	}
	offlineFailMu.Lock()
	anchorAfter := offlineLastProbe[dead.ID]
	offlineFailMu.Unlock()
	if !anchorAfter.Equal(anchorBefore) {
		t.Fatal("skipped round must not refresh the backoff anchor")
	}
	// 活实例在退避轮里被正常探测（第 4 轮）
	if aliveHits.Load() < 4 {
		t.Fatalf("alive peer probed %d times, want >= 4 (3 setup rounds + backoff round)", aliveHits.Load())
	}
}

func TestCheckInstance_ManualSuccessResetsBackoff(t *testing.T) {
	batchRouter(t) // 仅装配 store
	url, _ := countedSlowPeer(t, "0.0.1", 0)
	inst := batchInstance(t, "manual", url)
	batchReset(t, inst.ID)
	defer batchReset(t, inst.ID)

	// 计满退避 → 手动检查成功 → 计数清零、退避解除
	for i := 0; i < offlineBackoffThreshold; i++ {
		offlineFailRecord(inst.ID, "offline")
	}
	if !offlineBackoffGate(inst.ID) {
		t.Fatal("precondition: gate engaged")
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/instances/"+inst.ID+"/check", nil)
	c.Params = gin.Params{{Key: "id", Value: inst.ID}}
	CheckInstance(c)
	if w.Code != http.StatusOK {
		t.Fatalf("manual check status = %d body=%s", w.Code, w.Body.String())
	}
	offlineFailMu.Lock()
	_, hasCount := offlineFailCount[inst.ID]
	offlineFailMu.Unlock()
	if hasCount {
		t.Fatal("manual success must clear the backoff counter")
	}
	if offlineBackoffGate(inst.ID) {
		t.Fatal("backoff gate must release after manual success")
	}
}

func TestOfflineBackoffFor(t *testing.T) {
	cases := []struct {
		fails int
		want  time.Duration
	}{
		{0, 0}, {offlineBackoffThreshold - 1, 0},
		{offlineBackoffThreshold, offlineBackoffMin},
		{offlineBackoffThreshold + 1, offlineBackoffMid},
		{offlineBackoffThreshold + 2, offlineBackoffMax},
		{100, offlineBackoffMax},
	}
	for _, tc := range cases {
		if got := offlineBackoffFor(tc.fails); got != tc.want {
			t.Errorf("offlineBackoffFor(%d) = %v, want %v", tc.fails, got, tc.want)
		}
	}
}

func TestBuildLimitedResponse_UnknownForNeverProbed(t *testing.T) {
	batchRouter(t)
	inst := batchInstance(t, "fresh", "http://127.0.0.1:1")

	// 无在途轮（round=nil）：清单内实例全部回上次已知——无记录报 unknown 而非
	// offline（服务重启首屏缓存为空时健康实例不得被标红，评审必改①）
	rows := buildLimitedResponse(nil)
	if len(rows) != 1 || rows[0].ID != inst.ID || rows[0].Status != "unknown" || !rows[0].Pending {
		t.Fatalf("limited response without round: %+v", rows)
	}
}
