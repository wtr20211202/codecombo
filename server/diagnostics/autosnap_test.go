package diagnostics

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 自动快照单元测试（P-20261127-6 验证清单）：环形轮转 / 字节封顶退化保 2 /
// 原子写（写中途 kill 模拟）/ 坏文件读方 absent 降级 / tick 新鲜度跳过 /
// 恢复补采 1h 限流 / 与定时器汇合去重 / 功能关不采 / Redactor 落盘断言 /
// reqring+hosthistory 环内容完整 / 导出附带 present·absent 两态。
// 白盒测试：快照器/读方均为包内函数，不加公共 API（orchestrate_test 同款）。

// ── 夹具 ──────────────────────────────────────────────────────────────────

// seedWatchdog 注入一只假看门狗（不跑真 ticker——新鲜度判定要确定性）；
// 用例结束恢复原状态（与其他用例的真实/假看门狗互不串扰）
func seedWatchdog(t *testing.T, lastTick time.Time, stalls []StallRecord) {
	t.Helper()
	watchdogState.mu.Lock()
	prev := watchdogState.w
	watchdogState.w = &watchdog{
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
		started:  lastTick.Add(-time.Hour),
		lastTick: lastTick,
		stalls:   stalls,
	}
	watchdogState.mu.Unlock()
	t.Cleanup(func() {
		watchdogState.mu.Lock()
		watchdogState.w = prev
		watchdogState.mu.Unlock()
	})
}

func seedFreshWatchdog(t *testing.T, stalls ...StallRecord) {
	t.Helper()
	seedWatchdog(t, time.Now(), stalls)
}

// seedPeriodProvider 注入周期设置现读口（用例结束恢复）
func seedPeriodProvider(t *testing.T, mins int) {
	t.Helper()
	autoSnapRuntime.mu.Lock()
	prev := autoSnapRuntime.periodProvider
	autoSnapRuntime.periodProvider = func() int { return mins }
	autoSnapRuntime.mu.Unlock()
	t.Cleanup(func() {
		autoSnapRuntime.mu.Lock()
		autoSnapRuntime.periodProvider = prev
		autoSnapRuntime.mu.Unlock()
	})
}

// newTestSnapper 构造一只不跑 run() 循环的快照器（各 handler 由用例直接驱动
// ——循环分支的编排已在 collectAndReschedule/handle* 内联收口，白盒可测）。
// 周期表预挂 1h 不到期（armed/cfgArmed 同值，与 run() 初始化同形）
func newTestSnapper(t *testing.T, dir string, now func() time.Time) *autoSnapper {
	t.Helper()
	s := &autoSnapper{
		stop: make(chan struct{}),
		done: make(chan struct{}),
		dir:  AutoSnapshotDir(dir),
		red:  NewRedactor(dir, true),
		now:  now,
	}
	s.timer = time.NewTimer(time.Hour)
	s.armed = time.Hour
	s.cfgArmed = time.Hour
	t.Cleanup(func() { s.timer.Stop() })
	return s
}

func snapNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(AutoSnapshotDir(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil // 目录未建（功能关/零写入形态）=零份
		}
		t.Fatalf("read snap dir: %v", err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), autoSnapFilePrefix) && strings.HasSuffix(e.Name(), autoSnapFileExt) && !strings.HasSuffix(e.Name(), autoSnapTmpSuffix) {
			out = append(out, e.Name())
		}
	}
	return out
}

func writeBigSnap(t *testing.T, s *autoSnapper, name string, size int) {
	t.Helper()
	if err := s.atomicWrite(filepath.Join(s.dir, name), make([]byte, size)); err != nil {
		t.Fatalf("atomicWrite %s: %v", name, err)
	}
}

// ── S1：子集内容完整 + Redactor 落盘 ─────────────────────────────────────────

func TestAutoSnapshotCollectWritesCompleteDoc(t *testing.T) {
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	dir, _ := fixtureDir(t)
	seedFreshWatchdog(t)
	seedPeriodProvider(t, 360)
	seedWatchdogStalls(t)

	// reqring 环内容断言用（任务书：reqring+hosthistory 环内容完整）
	RecordRequest(RequestRecord{Route: "/api/slow", DurationMS: 1500, Status: 200, Method: "GET"})
	StartGoRuntime()
	t.Cleanup(StopGoRuntime)
	StartHostHistory()
	t.Cleanup(StopHostHistory)

	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	s.collect(triggerPeriodic, nil)

	names := snapNames(t, dir)
	if len(names) != 1 {
		t.Fatalf("snap files = %v, want exactly 1", names)
	}
	raw, err := os.ReadFile(filepath.Join(AutoSnapshotDir(dir), names[0]))
	if err != nil {
		t.Fatal(err)
	}
	var doc autoSnapshotDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("snapshot is not valid JSON: %v", err)
	}
	if doc.SchemaVersion != autoSnapSchemaVersion || doc.Kind != "auto-snapshot" {
		t.Fatalf("schemaVersion=%d kind=%q", doc.SchemaVersion, doc.Kind)
	}
	if doc.Trigger != triggerPeriodic || doc.IntervalMin != 360 {
		t.Fatalf("trigger=%q intervalMin=%d", doc.Trigger, doc.IntervalMin)
	}
	// 子集六段全在（评审 A1：requests + host-history 两个「重启清零」环必须入快照）
	ev := doc.Evidence
	if ev.GoRuntime == nil || ev.GoRuntime.Status != "ok" {
		t.Fatalf("goruntime section missing/nil status: %+v", ev.GoRuntime)
	}
	if ev.Routes == nil || ev.Routes.Status != "ok" {
		t.Fatalf("routes section missing: %+v", ev.Routes)
	}
	if ev.Requests == nil || len(ev.Requests.Requests) != 1 || ev.Requests.Requests[0].Route != "/api/slow" {
		t.Fatalf("requests ring incomplete: %+v", ev.Requests)
	}
	if ev.HostHistory == nil || ev.HostHistory.Status != "ok" {
		t.Fatalf("host-history section missing: %+v", ev.HostHistory)
	}
	if ev.Stalls == nil || ev.Stalls.Status != "ok" {
		t.Fatalf("stalls section missing: %+v", ev.Stalls)
	}
	if ev.Profiles.Goroutine == nil || ev.Profiles.Goroutine.Text == "" {
		t.Fatal("shallow goroutine profile text missing")
	}
	// 简版采集账在
	if len(doc.Collection) == 0 {
		t.Fatal("collection ledger missing")
	}
}

func seedWatchdogStalls(t *testing.T) {
	t.Helper()
	// stall 记录一条（content 完整性断言用）
	watchdogState.mu.Lock()
	if w := watchdogState.w; w != nil {
		w.stalls = append(w.stalls, StallRecord{Suspect: "stall", DurationMS: 2500})
	}
	watchdogState.mu.Unlock()
}

func TestAutoSnapshotRedactorOnDisk(t *testing.T) {
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	dir, _ := fixtureDir(t)
	seedFreshWatchdog(t)
	seedPeriodProvider(t, 360)
	// panic 摘要带敏感赋值 + 数据目录绝对路径（入环前中间件已截断，这里验
	// 快照侧 red.Line 的遮蔽+归一）
	RecordRequest(RequestRecord{
		Route: "/api/x", DurationMS: 1500, Status: 500, Panic: true,
		PanicSummary: "boom at token=supersecret123 inside " + filepath.Join(dir, "data", "secrets.txt"),
	})
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	s.collect(triggerPeriodic, nil)

	raw, err := os.ReadFile(filepath.Join(AutoSnapshotDir(dir), snapNames(t, dir)[0]))
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if strings.Contains(content, "supersecret123") {
		t.Fatal("secret token leaked into snapshot on disk")
	}
	if !strings.Contains(content, "***") {
		t.Fatal("masked value missing — Redactor.Line did not run on panic summary")
	}
	if strings.Contains(content, dir) {
		t.Fatal("data dir absolute path leaked — path normalization missing")
	}
	if !strings.Contains(content, "$DATA_DIR") {
		t.Fatal("expected $DATA_DIR placeholder in snapshot")
	}
}

// ── S1：环形轮转 + 字节封顶退化（评审 A2③）──────────────────────────────────

func TestAutoSnapshotRingRotation(t *testing.T) {
	dir, _ := fixtureDir(t)
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	for i := 1; i <= 5; i++ {
		writeBigSnap(t, s, "snap-20261130-12000"+itoa(i)+".json", 100)
	}
	s.sweepRetention()
	got := snapNames(t, dir)
	if len(got) != autoSnapKeepFiles {
		t.Fatalf("kept = %v (%d), want %d newest", got, len(got), autoSnapKeepFiles)
	}
	// 最旧两份被删，最新三份幸存
	if got[0] != "snap-20261130-120003.json" || got[2] != "snap-20261130-120005.json" {
		t.Fatalf("wrong survivors (oldest-first): %v", got)
	}
}

func TestAutoSnapshotByteCapEvictsOldestKeepsTwo(t *testing.T) {
	dir, _ := fixtureDir(t)
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	// 3 份 × 4MB = 12MB > 10MB：字节优先删最旧 → 2 份 × 4MB = 8MB ≤ 10MB
	for i := 1; i <= 3; i++ {
		writeBigSnap(t, s, "snap-20261130-12000"+itoa(i)+".json", 4<<20)
	}
	s.sweepRetention()
	got := snapNames(t, dir)
	if len(got) != 2 {
		t.Fatalf("kept = %v (%d), want 2 (byte cap wins over count cap, floor 2)", got, len(got))
	}
	if got[0] != "snap-20261130-120002.json" {
		t.Fatalf("oldest survivor = %s, want snap-20261130-120002.json", got[0])
	}
}

func TestAutoSnapshotByteCapFloorWinsOverBytes(t *testing.T) {
	dir, _ := fixtureDir(t)
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	// 2 份 × 6MB = 12MB > 10MB：保底 2 份赢过字节封顶（全删=功能自废）
	writeBigSnap(t, s, "snap-20261130-120001.json", 6<<20)
	writeBigSnap(t, s, "snap-20261130-120002.json", 6<<20)
	s.sweepRetention()
	if got := snapNames(t, dir); len(got) != autoSnapMinKeepFiles {
		t.Fatalf("kept = %d, want floor %d (byte cap must not delete below the floor)", len(got), autoSnapMinKeepFiles)
	}
}

// ── S2①：原子写 + 半截文件容错 ────────────────────────────────────────────────

func TestAutoSnapshotAtomicWriteLeavesNoTmp(t *testing.T) {
	dir, _ := fixtureDir(t)
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	if err := s.atomicWrite(filepath.Join(s.dir, "snap-x.json"), []byte(`{"kind":"auto-snapshot"}`)); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), autoSnapTmpSuffix) {
			t.Fatalf("tmp residue left after atomic write: %s", e.Name())
		}
	}
}

func TestAutoSnapshotHalfWrittenTmpIsIgnoredAndSwept(t *testing.T) {
	dir, _ := fixtureDir(t)
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	// 写中途被 kill 的模拟：半截 tmp 残留（正式文件从未落位）
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.dir, "snap-half.json"+autoSnapTmpSuffix), []byte(`{"kind":"auto-snap`), 0o600); err != nil {
		t.Fatal(err)
	}
	// 读方绝不把 tmp 当证据（glob 形态排除）
	if f := LatestAutoSnapshot(dir); f.Reason == "" {
		t.Fatal("half-written tmp must not be served as the latest snapshot")
	}
	if rep := AutoSnapshotList(dir); rep.Count != 0 || rep.LatestReason == "" {
		t.Fatalf("list must report absence for tmp-only dir: %+v", rep)
	}
	// sweep 回收残件
	s.sweepRetention()
	if _, err := os.Stat(filepath.Join(s.dir, "snap-half.json"+autoSnapTmpSuffix)); !os.IsNotExist(err) {
		t.Fatal("tmp residue must be swept")
	}
}

func TestAutoSnapshotCorruptLatestDegradesAbsent(t *testing.T) {
	dir, _ := fixtureDir(t)
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	// 磁盘损坏模拟：正式文件名、内容坏（tmp+rename 设计下不应出现，读者仍须容错）
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.dir, "snap-20261130-120000.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := LatestAutoSnapshot(dir)
	if len(f.Content) != 0 || f.Reason == "" {
		t.Fatalf("corrupt latest must degrade to absent+reason, got reason=%q", f.Reason)
	}
	rep := AutoSnapshotList(dir)
	if rep.Count != 0 || rep.Corrupt != 1 || rep.LatestReason == "" {
		t.Fatalf("list must surface corrupt count: %+v", rep)
	}
}

// ── S2②：tick 新鲜度门（停顿中不写盘）───────────────────────────────────────

func TestAutoSnapshotTickFreshnessGate(t *testing.T) {
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	dir, _ := fixtureDir(t)
	seedPeriodProvider(t, 360)
	// 停顿中模拟：watchdog 最近一次 tick 在 10s 前（3 连 tick 丢失）
	seedWatchdog(t, time.Now().Add(-10*time.Second), nil)
	fixed := time.Now()
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	s.handlePeriodicDue()
	if got := snapNames(t, dir); len(got) != 0 {
		t.Fatalf("stale tick must skip the round (no disk write during a possible stall), got %v", got)
	}
	// 恢复：新鲜 tick → 本轮采集
	seedFreshWatchdog(t)
	s.handlePeriodicDue()
	if got := snapNames(t, dir); len(got) != 1 {
		t.Fatalf("fresh tick must collect, got %d files", len(got))
	}
}

func TestAutoSnapshotDisabledPeriodSkips(t *testing.T) {
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	dir, _ := fixtureDir(t)
	seedFreshWatchdog(t)
	seedPeriodProvider(t, 0) // 显式关
	fixed := time.Now()
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	s.handlePeriodicDue()
	s.handleStallResume()
	if got := snapNames(t, dir); len(got) != 0 {
		t.Fatalf("period=0 must not collect (periodic or recovery), got %v", got)
	}
}

// ── S3：恢复补采限流 + 上下文标记 + 汇合去重 ────────────────────────────────

func TestAutoSnapshotRecoveryRateLimitAndContext(t *testing.T) {
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	dir, _ := fixtureDir(t)
	seedPeriodProvider(t, 360)
	stall := StallRecord{Suspect: "stall", DurationMS: 30000, StartedAt: "2026-11-30T11:00:00Z"}
	seedFreshWatchdog(t, stall)

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	clock := now
	s := newTestSnapper(t, dir, func() time.Time { return clock })

	// 第一次恢复：立即补采，trigger=stall-recovery + stall 上下文
	s.handleStallResume()
	names := snapNames(t, dir)
	if len(names) != 1 {
		t.Fatalf("first recovery must collect, got %v", names)
	}
	raw, _ := os.ReadFile(filepath.Join(AutoSnapshotDir(dir), names[0]))
	var doc autoSnapshotDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Trigger != triggerStallRecovery || doc.Stall == nil || doc.Stall.DurationMS != 30000 {
		t.Fatalf("recovery snapshot must carry stall context: trigger=%q stall=%+v", doc.Trigger, doc.Stall)
	}

	// 1h 内第二次恢复：限流跳过（不新增文件）
	clock = now.Add(30 * time.Minute)
	s.handleStallResume()
	if got := snapNames(t, dir); len(got) != 1 {
		t.Fatalf("recovery within 1h must be rate-limited, got %d files", len(got))
	}

	// 1h 后第三次：放行
	clock = now.Add(2 * time.Hour)
	s.handleStallResume()
	if got := snapNames(t, dir); len(got) != 2 {
		t.Fatalf("recovery after rate-limit window must collect, got %d files", len(got))
	}
}

func TestAutoSnapshotDedupeResetsTimerAndDrainsNotify(t *testing.T) {
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	dir, _ := fixtureDir(t)
	seedFreshWatchdog(t)
	seedPeriodProvider(t, 360)
	fixed := time.Now()
	s := newTestSnapper(t, dir, func() time.Time { return fixed })

	// 定时顺延与恢复信号同时到期的形态一：定时分支先跑——采集 periodic +
	// 排空恢复信号 + 重置周期表（两路径汇合点单次采集）
	notifyStallResume()
	s.handlePeriodicDue()
	if got := snapNames(t, dir); len(got) != 1 {
		t.Fatalf("converged round must collect exactly once, got %d", len(got))
	}
	select {
	case <-stallResumeNotify:
		t.Fatal("stall notify must be drained after a collection")
	default:
	}
	// 形态二：恢复分支先跑——补采 + 设限流锚 + 排空；紧随的第二次恢复信号
	// 落在 1h 限流窗内不再采集
	notifyStallResume()
	s.handleStallResume()
	if got := snapNames(t, dir); len(got) != 2 {
		t.Fatalf("recovery branch must collect once, got %d files", len(got))
	}
	s.handleStallResume()
	if got := snapNames(t, dir); len(got) != 2 {
		t.Fatalf("recovery within 1h must be rate-limited, got %d files", len(got))
	}
	select {
	case <-stallResumeNotify:
		t.Fatal("stall notify must be drained after a collection")
	default:
	}
}

// ── S3/A5：dump 顺手落盘 ─────────────────────────────────────────────────────

func TestAutoSnapshotDumpPersistAndRotation(t *testing.T) {
	dir, _ := fixtureDir(t)
	seedFreshWatchdog(t)
	seedPeriodProvider(t, 360)
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	for i := 0; i < autoSnapDumpKeepFiles+2; i++ {
		s.handleDumpPersist(GoroutineDump{
			CapturedAt: fixed.Format(time.RFC3339), TriggerMS: 12000,
			Text: "goroutine 1 [running]:\nmain.main\n", Bytes: 30,
		})
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	dumps := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), autoDumpFilePrefix) {
			dumps++
		}
	}
	if dumps != autoSnapDumpKeepFiles {
		t.Fatalf("dump files = %d, want %d (ring rotation)", dumps, autoSnapDumpKeepFiles)
	}
	// dump 落盘不影响快照份数
	if got := snapNames(t, dir); len(got) != 0 {
		t.Fatalf("dump persist must not create snapshot files, got %v", got)
	}
}

// ── 读方面（list/latest）────────────────────────────────────────────────────

func TestAutoSnapshotListAndLatest(t *testing.T) {
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	dir, _ := fixtureDir(t)
	seedFreshWatchdog(t)
	seedPeriodProvider(t, 360)
	stall := StallRecord{Suspect: "suspend", DurationMS: 60000}
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	s.collect(triggerPeriodic, nil)
	later := fixed.Add(10 * time.Minute)
	s.now = func() time.Time { return later }
	s.collect(triggerStallRecovery, &stall)

	rep := AutoSnapshotList(dir)
	if rep.Count != 2 || rep.TotalBytes <= 0 {
		t.Fatalf("list count=%d bytes=%d", rep.Count, rep.TotalBytes)
	}
	if rep.Items[0].Trigger != triggerStallRecovery || rep.Items[0].Stall == nil {
		t.Fatalf("newest-first list must put recovery snapshot first with stall marker: %+v", rep.Items[0])
	}
	if rep.Latest == nil || rep.Latest.File != rep.Items[0].File {
		t.Fatalf("latest pointer mismatch: %+v vs %+v", rep.Latest, rep.Items[0])
	}
	if rep.Dir != "$DATA_DIR/diagnostics/auto" {
		t.Fatalf("dir placeholder = %q", rep.Dir)
	}
	latest := LatestAutoSnapshot(dir)
	if len(latest.Content) == 0 || latest.Trigger != triggerStallRecovery {
		t.Fatalf("latest = trigger %q bytes %d", latest.Trigger, len(latest.Content))
	}
	if latest.Bytes > autoSnapAttachMaxBytes {
		t.Fatalf("latest exceeds attach cap: %d", latest.Bytes)
	}
}

func TestAutoSnapshotListEmptyDirAbsentReason(t *testing.T) {
	dir, _ := fixtureDir(t)
	rep := AutoSnapshotList(dir)
	if rep.Count != 0 || rep.Latest != nil || rep.LatestReason == "" {
		t.Fatalf("empty dir must report absence with reason: %+v", rep)
	}
	// 缺席缘由不得泄漏绝对路径（读方出口路径归一）
	if strings.Contains(rep.LatestReason, dir) {
		t.Fatalf("absence reason leaks the data dir path: %q", rep.LatestReason)
	}
	// 新装形态（目录不存在）同样缺席+缘由
	if rep := AutoSnapshotList(filepath.Join(dir, "missing-subdir")); rep.LatestReason == "" {
		t.Fatal("missing dir must report absence reason")
	}
}

// ── S4：导出附带 present / absent 两态 + probe 清单对账 ──────────────────────

func TestAutoSnapshotExportAttachPresentAndAbsent(t *testing.T) {
	dir, _ := fixtureDir(t)
	seedFreshWatchdog(t)
	seedPeriodProvider(t, 360)
	// 附带开关关：不产生 manifest 条目（clientReport「不在场不产生条目」同款）
	bundle, err := Plan(context.Background(), Options{DataDir: dir, Version: "t", Mask: true, AutoSnapshot: false})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range bundle.Manifest.Entries {
		if e.Name == autoSnapLatestName {
			t.Fatalf("autoSnapshot=0 must not produce the entry, got %+v", e)
		}
	}
	// 盘上无快照：absent + reason（缺席即证据）
	bundle, err = Plan(context.Background(), Options{DataDir: dir, Version: "t", Mask: true, AutoSnapshot: true})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range bundle.Manifest.Entries {
		if e.Name == autoSnapLatestName {
			found = true
			if e.Status != StatusAbsent || e.Reason == "" {
				t.Fatalf("absent entry expected with reason, got %+v", e)
			}
		}
	}
	if !found {
		t.Fatal("autoSnapshot=1 with no snapshot on disk must produce an absent entry")
	}
	// 盘上有快照：derived 条目 + 内容与盘面一致 + reason 注明采集时刻/口径
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	s := newTestSnapper(t, dir, func() time.Time { return fixed })
	s.collect(triggerPeriodic, nil)
	bundle, err = Plan(context.Background(), Options{DataDir: dir, Version: "t", Mask: true, AutoSnapshot: true})
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, e := range bundle.Manifest.Entries {
		if e.Name == autoSnapLatestName {
			found = true
			if e.Status != StatusDerived || e.IncludedBytes <= 0 {
				t.Fatalf("derived entry expected, got %+v", e)
			}
			if !strings.Contains(e.Reason, "trigger=periodic") || !strings.Contains(e.Reason, "masked at capture") {
				t.Fatalf("reason must document trigger + capture-time masking: %q", e.Reason)
			}
			for _, be := range bundle.entries {
				if be.meta.Name == autoSnapLatestName && be.content != nil {
					// 附带内容必须与盘面字节一致（只读搬运，不重渲染）
					diskNames := snapNames(t, dir)
					if len(diskNames) == 0 {
						t.Fatal("expected one snapshot on disk")
					}
					disk, rerr := os.ReadFile(filepath.Join(AutoSnapshotDir(dir), diskNames[0]))
					if rerr != nil {
						t.Fatal(rerr)
					}
					if string(be.content) != string(disk) {
						t.Fatal("attached content differs from on-disk snapshot")
					}
					var doc autoSnapshotDoc
					if jerr := json.Unmarshal(be.content, &doc); jerr != nil {
						t.Fatalf("attached snapshot not valid JSON: %v", jerr)
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("derived auto/latest-snapshot.json entry missing with snapshot on disk")
	}
	// probe 清单登记（评审 A4）
	probe, err := Probe(Options{DataDir: dir, Version: "t"})
	if err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, n := range probe.Derived {
		if n == autoSnapLatestName {
			listed = true
		}
	}
	if !listed {
		t.Fatal("probeDerivedFiles must register the conditional auto snapshot entry")
	}
	noted := false
	for _, n := range probe.Notes {
		if strings.Contains(n, "auto/latest-snapshot.json") && strings.Contains(n, "CONDITIONAL") {
			noted = true
		}
	}
	if !noted {
		t.Fatal("probe notes must declare the conditional entry semantics")
	}
}

// ── 生命周期（Start/Stop 幂等 + 功能关不写盘）────────────────────────────────

func TestAutoSnapshotStartStopLifecycle(t *testing.T) {
	dir, _ := fixtureDir(t)
	t.Cleanup(ResetAutoSnapshotForTesting)
	StartAutoSnapshot(dir)
	StartAutoSnapshot(dir) // 幂等
	if !AutoSnapshotRunning() {
		t.Fatal("snapper must be running after StartAutoSnapshot")
	}
	ResetAutoSnapshotForTesting()
	if AutoSnapshotRunning() {
		t.Fatal("snapper must be stopped after ResetAutoSnapshotForTesting")
	}
	// 停止后盘面零写入（周期默认 360min，测试窗内本就不该有文件；stop 后
	// goroutine 已退出，连 dump 交接通道也不会再有消费者写盘）
	if got := snapNames(t, dir); len(got) != 0 {
		t.Fatalf("no snapshot expected in lifecycle test, got %v", got)
	}
}
