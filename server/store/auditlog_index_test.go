package store_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"codecombo/server/filestore"
	"codecombo/server/store"
)

// ─── 内存索引读面（P-20261223-1）─────────────────────────────────────────────
// 断言口径（评审建议①采纳）：Get 次数断言全部先预热（WarmIndex）再计数——
// 索引未构建时首个读会触发单飞全量构建，「页大小次读」只在构建完成的稳态成立。

// countingDocStore 记 Get/List 次数的 DocumentStore 包装（内嵌真实 filestore，
// 其余方法原样转发——零值接口转发会 nil panic，failDocStore 同款惯例）
type countingDocStore struct {
	store.DocumentStore
	gets  atomic.Int64
	lists atomic.Int64
}

func (c *countingDocStore) Get(kind, key string) ([]byte, error) {
	c.gets.Add(1)
	return c.DocumentStore.Get(kind, key)
}

func (c *countingDocStore) List(kind string, opts store.ListOpts) ([]string, int, error) {
	c.lists.Add(1)
	return c.DocumentStore.List(kind, opts)
}

// gateListDocStore 构建者进入键列举即停在 gate 上（close 放行）——单飞测试用：
// 构建者泊在 List 里时，其余读者必须等同一结果而不是各自再扫一遍
type gateListDocStore struct {
	store.DocumentStore
	gate      chan struct{} // close 即放行
	entered   chan struct{} // 容量 1：构建者首次进入通知（非阻塞发送）
	listCalls atomic.Int64
}

func (g *gateListDocStore) List(kind string, opts store.ListOpts) ([]string, int, error) {
	g.listCalls.Add(1)
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.gate
	return g.DocumentStore.List(kind, opts)
}

// gateGetDocStore 逐键回读停在 gate 上——staging 测试用：构建者读到一半时，
// Append 必须暂存即返而不是等待构建完成
type gateGetDocStore struct {
	store.DocumentStore
	gate    chan struct{} // close 即放行
	entered chan struct{} // 容量 1：首次进入通知（非阻塞发送）
}

func (g *gateGetDocStore) Get(kind, key string) ([]byte, error) {
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.gate
	return g.DocumentStore.Get(kind, key)
}

// flakyListDocStore 前 failures 次 List 恒败（先减后判）——预热失败重试用
type flakyListDocStore struct {
	store.DocumentStore
	failures atomic.Int64
}

func (f *flakyListDocStore) List(kind string, opts store.ListOpts) ([]string, int, error) {
	if f.failures.Add(-1) >= 0 {
		return nil, 0, errors.New("listing failed (injected)")
	}
	return f.DocumentStore.List(kind, opts)
}

// auditKindDir filestore 的 kind 目录布局（<dataDir>/data/<kind>/，kindDir 同款）：
// 大量级种子绕过 Append 直写盘面用——5000 条走 Append 要付 5000 次 fsync
// （本机实测 ~10s），读路径计数与落盘通道无关，直写同一盘面形态即可
func auditKindDir(dataDir string) string {
	return filepath.Join(dataDir, "data", "auditlog")
}

// seedAuditFiles 直写 n 条种子事件（ID=seed-<序号>，Time 随序号递增 1s——
// 复合序倒排即序号降序）
func seedAuditFiles(t *testing.T, kindDir string, n int) {
	t.Helper()
	if err := os.MkdirAll(kindDir, 0o755); err != nil {
		t.Fatalf("mkdir kind dir: %v", err)
	}
	base := time.Now().Add(-2 * time.Hour)
	for i := 0; i < n; i++ {
		e := store.AuditEvent{
			ID:     fmt.Sprintf("seed-%05d", i),
			Time:   base.Add(time.Duration(i) * time.Second),
			Action: store.AuditUnlock,
			Result: store.AuditResultSuccess,
			Detail: fmt.Sprintf("seed %d", i),
		}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal seed: %v", err)
		}
		if err := os.WriteFile(filepath.Join(kindDir, e.ID+".json"), b, 0o600); err != nil {
			t.Fatalf("write seed: %v", err)
		}
	}
}

// TestAuditLog_IndexPageReadBudget 稳态读面预算（P-20261223-1 的核心断言）：
// 5000 条预热后，List(20,0) 只付 ≤20 次单键读；500 条一页的分页循环（每日
// 巡检/CSV 导出的真实形态）整轮恰读一遍 5000 次——被替换的全量读实现同场景
// 是 10 页 × 5000 = 5 万次；Count / 未超限 EnforceMaxEntries / 无可删
// CleanupBefore 零内容读；Append 只走增量插序、绝不触发重建
func TestAuditLog_IndexPageReadBudget(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	doc := &countingDocStore{DocumentStore: filestore.New(dataDir)}
	r := store.NewAuditLogRepo(doc)
	seedAuditFiles(t, auditKindDir(dataDir), 5000)

	if err := r.WarmIndex(); err != nil {
		t.Fatalf("WarmIndex: %v", err)
	}
	startGets, startLists := doc.gets.Load(), doc.lists.Load()

	page, total, err := r.List(20, 0)
	if err != nil || total != 5000 || len(page) != 20 {
		t.Fatalf("List(20,0): len=%d total=%d err=%v, want 20/5000/nil", len(page), total, err)
	}
	if got := doc.gets.Load() - startGets; got > 20 {
		t.Fatalf("List(20,0) made %d Gets, want <= 20 (page-sized reads only)", got)
	}

	// 分页循环：500 条一页翻到底，整轮恰 5000 次 Get（读一遍）
	startGets = doc.gets.Load()
	pulled, pages := 0, 0
	for offset := 0; ; offset += 500 {
		page, total, err := r.List(500, offset)
		if err != nil {
			t.Fatalf("List(500,%d): %v", offset, err)
		}
		pulled += len(page)
		pages++
		if len(page) < 500 || offset+500 >= total {
			break
		}
	}
	if pulled != 5000 || pages != 10 {
		t.Fatalf("pagination loop pulled=%d across %d pages, want 5000/10", pulled, pages)
	}
	if got := doc.gets.Load() - startGets; got != 5000 {
		t.Fatalf("full pagination loop made %d Gets, want exactly 5000 (one pass)", got)
	}

	// Count / CleanupBefore（无可删）/ 未超限 EnforceMaxEntries：零内容读
	startGets = doc.gets.Load()
	if n, err := r.Count(); err != nil || n != 5000 {
		t.Fatalf("Count: n=%d err=%v, want 5000/nil", n, err)
	}
	if n, err := r.CleanupBefore(time.Now().Add(-3 * time.Hour)); err != nil || n != 0 {
		t.Fatalf("CleanupBefore: n=%d err=%v, want 0/nil", n, err)
	}
	if n, err := r.EnforceMaxEntries(store.MaxAuditEntries); err != nil || n != 0 {
		t.Fatalf("EnforceMaxEntries: n=%d err=%v, want 0/nil", n, err)
	}
	if got := doc.gets.Load() - startGets; got != 0 {
		t.Fatalf("Count/CleanupBefore/EnforceMaxEntries made %d Gets, want 0", got)
	}

	// Append 后立即可查（total 5001）且不触发全量重建
	r.Append(store.AuditEvent{Action: store.AuditTokenCreate, Result: store.AuditResultSuccess})
	if got := doc.lists.Load() - startLists; got != 0 {
		t.Fatalf("Append triggered %d re-listings, want 0 (incremental insert only)", got)
	}
	if _, total, err := r.List(0, 0); err != nil || total != 5001 {
		t.Fatalf("List after Append: total=%d err=%v, want 5001/nil", total, err)
	}
}

// TestAuditLog_IndexAppendVisibleAndPositioned 写入后立即可查且位置正确：
// 缓冲刷新的访客事件 Time 旧于最新条目（FlushViewAudits 批量入账形态，不恒在
// 队首）——落点由复合键二分决定，倒序全序不打折
func TestAuditLog_IndexAppendVisibleAndPositioned(t *testing.T) {
	r := newAuditTestStore(t)
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 3; i++ {
		r.Append(store.AuditEvent{
			ID:     fmt.Sprintf("evt-%d", i),
			Time:   base.Add(time.Duration(i) * time.Minute),
			Action: store.AuditUnlock,
			Result: store.AuditResultSuccess,
		})
	}
	if err := r.WarmIndex(); err != nil {
		t.Fatalf("WarmIndex: %v", err)
	}
	r.Append(store.AuditEvent{
		ID:     "evt-backdated",
		Time:   base.Add(90 * time.Second), // 介于 evt-1 与 evt-2 之间
		Action: store.AuditShareView,
		Result: store.AuditResultSuccess,
	})
	events, total, err := r.List(0, 0)
	if err != nil || total != 4 {
		t.Fatalf("List: total=%d err=%v, want 4/nil", total, err)
	}
	want := []string{"evt-2", "evt-backdated", "evt-1", "evt-0"}
	for i, id := range want {
		if events[i].ID != id {
			t.Fatalf("position %d: got %q, want %q (full order %v)", i, events[i].ID, id, want)
		}
	}
}

// TestAuditLog_IndexStagingDuringBuild 构建期间入账的事件不漏不重：构建者泊在
// 逐键回读时 Append 返回（暂存即返，尽力而为红线——绝不等待分钟级预热），
// 放行后合并收编，事件恰出现一次
func TestAuditLog_IndexStagingDuringBuild(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	seedAuditFiles(t, auditKindDir(dataDir), 3)
	gated := &gateGetDocStore{DocumentStore: filestore.New(dataDir), gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	r := store.NewAuditLogRepo(gated)

	warmed := make(chan error, 1)
	go func() { warmed <- r.WarmIndex() }()
	select {
	case <-gated.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("build never entered first Get")
	}

	appended := make(chan struct{})
	go func() {
		r.Append(store.AuditEvent{
			ID:     "evt-mid-build",
			Time:   time.Now(),
			Action: store.AuditShareView,
			Result: store.AuditResultSuccess,
		})
		close(appended)
	}()
	select {
	case <-appended:
	case <-time.After(2 * time.Second):
		t.Fatal("Append blocked on in-flight index build (must stage and return)")
	}
	close(gated.gate)
	if err := <-warmed; err != nil {
		t.Fatalf("WarmIndex: %v", err)
	}
	events, total, err := r.List(0, 0)
	if err != nil || total != 4 {
		t.Fatalf("List: total=%d err=%v, want 4/nil", total, err)
	}
	seen := 0
	for _, e := range events {
		if e.ID == "evt-mid-build" {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("mid-build event appeared %d times, want exactly 1 (no loss, no dupe)", seen)
	}
}

// TestAuditLog_IndexWarmSingleFlight 预热单飞：构建者泊在键列举时并发的读请求
// 等同一结果——列举只发生一次，无人各自再扫一遍全仓
func TestAuditLog_IndexWarmSingleFlight(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	seedAuditFiles(t, auditKindDir(dataDir), 7)
	gated := &gateListDocStore{DocumentStore: filestore.New(dataDir), gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	r := store.NewAuditLogRepo(gated)

	const readers = 5
	results := make(chan int, readers)
	var wg sync.WaitGroup
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, total, err := r.List(3, 0)
			if err == nil {
				results <- total
			}
		}()
	}
	select {
	case <-gated.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("builder never entered listing")
	}
	// 给其余读者留出排队上单飞的时间窗
	time.Sleep(100 * time.Millisecond)
	if got := gated.listCalls.Load(); got != 1 {
		t.Fatalf("listing entered %d times concurrently, want exactly 1 (single flight)", got)
	}
	close(gated.gate)
	wg.Wait()
	for i := 0; i < readers; i++ {
		select {
		case total := <-results:
			if total != 7 {
				t.Fatalf("reader got total=%d, want 7", total)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d/%d readers finished", i, readers)
		}
	}
}

// TestAuditLog_IndexWarmFailureRetryByNextUse 预热失败不缓存：每次 WarmIndex
// 都真实重试，恢复后读面可用（组合根的 30s 延迟补试与首用同步重建共用此语义）
func TestAuditLog_IndexWarmFailureRetryByNextUse(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	seedAuditFiles(t, auditKindDir(dataDir), 2)
	flaky := &flakyListDocStore{DocumentStore: filestore.New(dataDir)}
	flaky.failures.Store(2)
	r := store.NewAuditLogRepo(flaky)

	if err := r.WarmIndex(); err == nil {
		t.Fatal("first WarmIndex must surface the listing failure")
	}
	if err := r.WarmIndex(); err == nil {
		t.Fatal("second WarmIndex must retry (failure must not be cached)")
	}
	if err := r.WarmIndex(); err != nil {
		t.Fatalf("third WarmIndex must succeed, got %v", err)
	}
	if _, total, err := r.List(0, 0); err != nil || total != 2 {
		t.Fatalf("List after recovered warm: total=%d err=%v, want 2/nil", total, err)
	}
}

// TestAuditLog_IndexSelfHealMissingFile 外部删除的自愈：文件绕过删除通道消失
// 后，翻页回读失败即把条目移出索引（total 随之收敛），且剔除是持久的
func TestAuditLog_IndexSelfHealMissingFile(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	kindDir := auditKindDir(dataDir)
	seedAuditFiles(t, kindDir, 3)
	r := store.NewAuditLogRepo(filestore.New(dataDir))
	if err := r.WarmIndex(); err != nil {
		t.Fatalf("WarmIndex: %v", err)
	}
	if err := os.Remove(filepath.Join(kindDir, "seed-00001.json")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	events, total, err := r.List(0, 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 2 || len(events) != 2 {
		t.Fatalf("self-heal: total=%d len=%d, want 2/2", total, len(events))
	}
	for _, e := range events {
		if e.ID == "seed-00001" {
			t.Fatal("deleted event still served")
		}
	}
	if _, total2, _ := r.List(0, 0); total2 != 2 {
		t.Fatalf("second List total=%d, want 2 (removal must persist)", total2)
	}
}

// TestAuditLog_CountFallbackBeforeWarm 未预热时 Count 回落 doc.Count（只读目录
// 项、零内容读），且不为取个数触发全量构建；预热后走 len(idx)
func TestAuditLog_CountFallbackBeforeWarm(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	doc := &countingDocStore{DocumentStore: filestore.New(dataDir)}
	r := store.NewAuditLogRepo(doc)
	seedAuditFiles(t, auditKindDir(dataDir), 4)

	if n, err := r.Count(); err != nil || n != 4 {
		t.Fatalf("Count before warm: n=%d err=%v, want 4/nil", n, err)
	}
	if doc.gets.Load() != 0 || doc.lists.Load() != 0 {
		t.Fatalf("Count must not trigger index build: gets=%d lists=%d", doc.gets.Load(), doc.lists.Load())
	}
	if err := r.WarmIndex(); err != nil {
		t.Fatalf("WarmIndex: %v", err)
	}
	if n, err := r.Count(); err != nil || n != 4 {
		t.Fatalf("Count after warm: n=%d err=%v, want 4/nil", n, err)
	}
}

// writeExternalAuditDoc 绕过 Append 直写一条盘面文档（P-20261223-1 Reconcile
// 测试用）：与 e2e audit-archive 注入过期事件同形态——数据面备份回灌/手工
// 拷入也属此族，索引不感知直到巡更入口校对
func writeExternalAuditDoc(t *testing.T, kindDir, id string, at time.Time, action, detail string) {
	t.Helper()
	b, err := json.Marshal(store.AuditEvent{
		ID:     id,
		Time:   at,
		Action: action,
		Result: store.AuditResultSuccess,
		Detail: detail,
	})
	if err != nil {
		t.Fatalf("marshal external doc: %v", err)
	}
	if err := os.WriteFile(filepath.Join(kindDir, id+".json"), b, 0o600); err != nil {
		t.Fatalf("write external doc: %v", err)
	}
}

// TestAuditLog_IndexReconcileAdoptsExternalFiles 盘面 parity 校对收编外部直写：
// 预热后绕过 Append 落盘的文档索引不感知（Count 仍走索引），巡更入口的
// ReconcileIndex 校出盘面多出未知文件 → 单飞重建收编，读面恢复盘面级口径；
// 一致后的再校对是零内容读的 no-op（无重建）
func TestAuditLog_IndexReconcileAdoptsExternalFiles(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	kindDir := auditKindDir(dataDir)
	doc := &countingDocStore{DocumentStore: filestore.New(dataDir)}
	r := store.NewAuditLogRepo(doc)
	seedAuditFiles(t, kindDir, 2)
	if err := r.WarmIndex(); err != nil {
		t.Fatalf("WarmIndex: %v", err)
	}

	// 外部直写一条最新事件（Time 新于全部种子 → 收编后应排索引头部）
	externalAt := time.Now().Add(time.Hour)
	writeExternalAuditDoc(t, kindDir, "external-001", externalAt, store.AuditShareView, "P-1 external write")

	// 索引盲区：Count 就绪走 len(idx)，外部文件不计入
	if n, err := r.Count(); err != nil || n != 2 {
		t.Fatalf("Count before reconcile: n=%d err=%v, want 2/nil (index blind to external file)", n, err)
	}
	// 未校对时 List 也看不到（只信索引）
	if _, total, _ := r.List(0, 0); total != 2 {
		t.Fatalf("List before reconcile: total=%d, want 2", total)
	}

	if err := r.ReconcileIndex(); err != nil {
		t.Fatalf("ReconcileIndex: %v", err)
	}
	events, total, err := r.List(0, 0)
	if err != nil || total != 3 {
		t.Fatalf("List after reconcile: total=%d err=%v, want 3/nil", total, err)
	}
	if len(events) == 0 || events[0].ID != "external-001" {
		t.Fatalf("external doc not adopted at head: first=%v (want external-001)", events[0].ID)
	}

	// 一致后再校对：no-op，零内容读（重建会付出 len 次单键读，这里必须为 0）
	startGets := doc.gets.Load()
	if err := r.ReconcileIndex(); err != nil {
		t.Fatalf("second ReconcileIndex: %v", err)
	}
	if got := doc.gets.Load() - startGets; got != 0 {
		t.Fatalf("no-op reconcile made %d Gets, want 0 (no rebuild on parity)", got)
	}
}

// TestAuditLog_IndexReconcileBuildsWhenCold 未就绪时的校对等价预热：不读盘面
// 计数先（此时无索引可比），直接走 ensureIndex 单飞构建
func TestAuditLog_IndexReconcileBuildsWhenCold(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	doc := &countingDocStore{DocumentStore: filestore.New(dataDir)}
	r := store.NewAuditLogRepo(doc)
	seedAuditFiles(t, auditKindDir(dataDir), 3)

	if err := r.ReconcileIndex(); err != nil {
		t.Fatalf("ReconcileIndex cold: %v", err)
	}
	if _, total, err := r.List(0, 0); err != nil || total != 3 {
		t.Fatalf("List after cold reconcile: total=%d err=%v, want 3/nil", total, err)
	}
}
