package diagnostics

import (
	"context"
	"runtime/pprof"
	"strings"
	"testing"
	"time"
)

// P-20261127-2 S0 快照测试：「行为零变化」的机械定义。
//
// 既有断言全部走 byName（collector_test.go）或单函数白盒，没有任何测试钉住
// 两份全序——采集器重构（Plan() 编排解体）期间最容易出的回归就是「载荷没变、
// 顺序变了」。本测试把顺序钉死：
//  1. ProbeResult 在 state/collection-report.json 中的全序（= 探针执行序）；
//  2. manifest 条目全序（装配表 + raw 追加 + manifest.json 落位 index 1）。
//
// 平台命令段的 ID 序逐平台用字面量钉死（不镜像 platformCommands() 实现——
// 镜像实现等于没钉）；每条命令无论成功/skipped 都登记账本条目，所以 ID 序
// 与命令在本机是否存在无关，只随命令表变化。
func TestSnapshotProbeAndManifestOrder(t *testing.T) {
	dir, now := fixtureDir(t)
	today := now.Format(dailyLogDateLayout)
	yesterday := now.AddDate(0, 0, -1).Format(dailyLogDateLayout)
	// LogDays 默认 3：窗口 = today + 前 2 个日历日；前 2 天无文件 → 按日缺席证据
	absentDay := now.AddDate(0, 0, -2).Format(dailyLogDateLayout)

	wantProbes := []string{
		// ① 原文装箱计划（唯一 first 位）
		"files:plan",
		// ② 逐文件日志分析（raw 计划序，只分析 logs/ 下 present/truncated）
		"analysis:logs/codecombo-" + today + ".log",
		"analysis:logs/simple-coding-" + yesterday + ".log",
		"analysis:logs/update.log",
		"analysis:logs/dsh-web.log",
		"analysis:logs/extra.log",
		// ③ 平台基线：statfs 先行，命令表逐条登记
		"statfs:dataDir",
	}
	switch runtimeGOOS() {
	case "windows":
		wantProbes = append(wantProbes,
			"command:windows-ver", "command:windows-service", "command:windows-listeners",
			"command:windows-memory", "command:windows-os-cim")
	case "linux":
		wantProbes = append(wantProbes,
			"command:uname", "command:systemd-unit", "command:systemd-journal",
			"command:dmesg-tail", "command:listeners", "command:process-tree")
	case "darwin":
		wantProbes = append(wantProbes,
			"command:uname", "command:sw-vers", "command:launchd-job",
			"command:listeners", "command:process-tree", "command:memory-sysctl")
	default:
		t.Skipf("no pinned command table for GOOS %q", runtimeGOOS())
	}
	wantProbes = append(wantProbes,
		// ④ 宿主/进程/网络/TLS（含包内日志的 TLS 摘要；process-top 是
		// P-20261223-8 S3 的 deep 档进程归因，shallow 也登记 skipped 账目）
		"proc:host", "proc:process", "proc:process-top", "proc:net", "tls:cert", "analysis:tls-summary",
		// ⑤⑥⑦ 走查面（large-files 仅在 storage walk 未超时才登记）
		"walk:storage", "walk:large-files", "walk:inventory", "analysis:dsh-web.log",
	)

	wantEntries := []string{
		// 装配表（manifest.json 物理落位 index 1，下载先见包内清单）
		"README.txt", "manifest.json",
		"logs-summary.txt", "slow-requests.txt", "stalls.txt", "errors.txt",
		"dsh-summary.txt", "platform.txt", "tls-summary.txt",
		"state/host.json", "state/process-top.json", "state/host-history.json", "state/goruntime.json",
		"state/routes.json", "state/access-summary.json", "state/net.json", "state/tls.json",
		"state/requests.json", "state/stalls.json", "state/store-write.json",
		"state/share-health.json", "state/self-probe.json", "state/ws-attach.json",
		"state/runtime.json", "state/selfcheck.json",
		"state/update-status.json", "state/data-dir-inventory.txt",
		"state/storage.json", "state/large-files.json", "state/collection-report.json",
		// raw 追加段（raw 计划序：按日新→旧 → 更新链 → 根期望 → 轮转历史 →
		// 通配余项 → 按日缺席）
		"logs/codecombo-" + today + ".log",
		"logs/simple-coding-" + yesterday + ".log",
		"logs/update.log", "logs/update-subprocess.log", "logs/update-restart.log", "logs/crash.log",
		"logs/dsh-web.log", "state/update-result.json", "state/pid.txt",
		"logs/crash.log.1", "logs/update-subprocess.log.1",
		"logs/extra.log",
		"logs/codecombo-" + absentDay + ".log",
	}

	b, err := Plan(context.Background(), Options{DataDir: dir, Version: "9.9.9", Now: now, Mask: true})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	assertProbeOrder(t, b, wantProbes)
	assertEntryOrder(t, b, wantEntries)
}

// deep 序与 shallow 的差集只有 profile 段：Runtime==nil（测试/CLI 形态）时
// 深采不装机，只在账本尾部补一条 profile:* 的 skipped 声明，manifest 不变。
// profiles/* 真入包的序（cpu/heap/block/mutex/goroutine）由
// TestDeepPlanPacksProfilesShallowDoesNot 与装配表原文钉住。
func TestSnapshotDeepProbeOrder(t *testing.T) {
	dir, now := fixtureDir(t)
	today := now.Format(dailyLogDateLayout)
	yesterday := now.AddDate(0, 0, -1).Format(dailyLogDateLayout)

	wantProbes := []string{
		"files:plan",
		"analysis:logs/codecombo-" + today + ".log",
		"analysis:logs/simple-coding-" + yesterday + ".log",
		"analysis:logs/update.log",
		"analysis:logs/dsh-web.log",
		"analysis:logs/extra.log",
		"statfs:dataDir",
	}
	switch runtimeGOOS() {
	case "windows":
		wantProbes = append(wantProbes,
			"command:windows-ver", "command:windows-service", "command:windows-listeners",
			"command:windows-memory", "command:windows-os-cim")
	case "linux":
		wantProbes = append(wantProbes,
			"command:uname", "command:systemd-unit", "command:systemd-journal",
			"command:dmesg-tail", "command:listeners", "command:process-tree")
	case "darwin":
		wantProbes = append(wantProbes,
			"command:uname", "command:sw-vers", "command:launchd-job",
			"command:listeners", "command:process-tree", "command:memory-sysctl")
	default:
		t.Skipf("no pinned command table for GOOS %q", runtimeGOOS())
	}
	wantProbes = append(wantProbes,
		"proc:host", "proc:process", "proc:process-top", "proc:net", "tls:cert", "analysis:tls-summary",
		"walk:storage", "walk:large-files", "walk:inventory", "analysis:dsh-web.log",
		"profile:*", // deep+CLI 形态：档案不装机的声明条目（账本尾部）
	)

	wantEntries := []string{
		"README.txt", "manifest.json",
		"logs-summary.txt", "slow-requests.txt", "stalls.txt", "errors.txt",
		"dsh-summary.txt", "platform.txt", "tls-summary.txt",
		"state/host.json", "state/process-top.json", "state/host-history.json", "state/goruntime.json",
		"state/routes.json", "state/access-summary.json", "state/net.json", "state/tls.json",
		"state/requests.json", "state/stalls.json", "state/store-write.json",
		"state/share-health.json", "state/self-probe.json", "state/ws-attach.json",
		"state/runtime.json", "state/selfcheck.json",
		"state/update-status.json", "state/data-dir-inventory.txt",
		"state/storage.json", "state/large-files.json", "state/collection-report.json",
		"logs/codecombo-" + today + ".log",
		"logs/simple-coding-" + yesterday + ".log",
		"logs/update.log", "logs/update-subprocess.log", "logs/update-restart.log", "logs/crash.log",
		"logs/dsh-web.log", "state/update-result.json", "state/pid.txt",
		"logs/crash.log.1", "logs/update-subprocess.log.1",
		"logs/extra.log",
		"logs/codecombo-" + now.AddDate(0, 0, -2).Format(dailyLogDateLayout) + ".log",
	}

	b, err := Plan(context.Background(), Options{DataDir: dir, Version: "9.9.9", Now: now, Mask: true, Deep: true})
	if err != nil {
		t.Fatalf("Plan(deep): %v", err)
	}
	assertProbeOrder(t, b, wantProbes)
	assertEntryOrder(t, b, wantEntries)
}

func assertProbeOrder(t *testing.T, b *Bundle, want []string) {
	t.Helper()
	got := b.Report.Probes()
	if len(got) != len(want) {
		ids := make([]string, 0, len(got))
		for _, p := range got {
			ids = append(ids, p.ID)
		}
		t.Fatalf("ProbeResult sequence drifted: got %d entries %v, want %d %v", len(got), ids, len(want), want)
	}
	for i, p := range got {
		if p.ID != want[i] {
			t.Fatalf("ProbeResult[%d] = %q, want %q (full got-sequence above/below drift)", i, p.ID, want[i])
		}
	}
}

func assertEntryOrder(t *testing.T, b *Bundle, want []string) {
	t.Helper()
	if len(b.Manifest.Entries) != len(want) {
		names := make([]string, 0, len(b.Manifest.Entries))
		for _, e := range b.Manifest.Entries {
			names = append(names, e.Name)
		}
		t.Fatalf("manifest entry sequence drifted: got %d entries %v, want %d %v", len(b.Manifest.Entries), names, len(want), want)
	}
	for i, e := range b.Manifest.Entries {
		if e.Name != want[i] {
			t.Fatalf("manifest entry[%d] = %q, want %q", i, e.Name, want[i])
		}
	}
}

// newTestStepEnv 单探针白盒测试共享的 env 构造（与 Plan 同一入口 newStepEnv，
// 不另起测试专用装配线）
func newTestStepEnv(t *testing.T, dir string, now time.Time) *stepEnv {
	t.Helper()
	opts := Options{DataDir: dir, Version: "t", Now: now, Mask: true}
	if err := normalizeOptions(&opts); err != nil {
		t.Fatalf("normalizeOptions: %v", err)
	}
	return newStepEnv(context.Background(), opts, 20*time.Second)
}

// P-20261127-2 单探针可测回归：编排单元脱离 Plan() 全链独立调用与断言。
// 依赖前序载荷的单元（①→② 等）由测试预供黑板——这同时是黑板数据流形状的
// 契约测试：黑板上少供/错供载荷，这里先红。
func TestStepLogAnalysisConsumesRawFromBoard(t *testing.T) {
	dir, now := fixtureDir(t)
	env := newTestStepEnv(t, dir, now)
	// 预供 ① 载荷（黑板数据流：①raw 计划 → ②日志分析消费）
	raw, _ := planRawFiles(env.opts, env.red, env.logDir)
	env.board.raw = raw

	logAnalysisStep{}.run(env)

	if env.board.an == nil {
		t.Fatal("step must leave the analyzer on the board")
	}
	if env.board.summaryText == "" {
		t.Fatal("summary text missing")
	}
	if !strings.Contains(env.board.errorsText, "WARN/ERROR") {
		t.Fatalf("errors text missing header: %q", env.board.errorsText)
	}
	// 账本条目：逐文件 analysis:*（ Present 的 logs/ 面）
	ids := probeIDs(env.report)
	if len(ids) == 0 {
		t.Fatal("analysis ledger must carry per-file entries")
	}
	for _, id := range ids {
		if !strings.HasPrefix(id, "analysis:") {
			t.Fatalf("unexpected ledger id %q", id)
		}
	}
}

func TestStepDshSummaryStandalone(t *testing.T) {
	dir, now := fixtureDir(t) // 夹具 DataDir 根有 dsh-web.log
	env := newTestStepEnv(t, dir, now)

	dshSummaryStep{}.run(env)

	if env.board.dsh.text == "" {
		t.Fatal("dsh summary text must land on the board")
	}
	if got := probeIDs(env.report); len(got) != 1 || got[0] != "analysis:dsh-web.log" {
		t.Fatalf("ledger = %v, want [analysis:dsh-web.log]", got)
	}
	// 缺席形态：absent → skipped，不报错不空文本（缺席即证据的账本面）
	env2 := newTestStepEnv(t, t.TempDir(), now)
	dshSummaryStep{}.run(env2)
	if env2.board.dsh.status != ProbeSkipped {
		t.Fatalf("absent dsh-web.log must be skipped, got %q", env2.board.dsh.status)
	}
	if !strings.Contains(env2.board.dsh.text, "absent") {
		t.Fatalf("absent form must say so: %q", env2.board.dsh.text)
	}
}

func probeIDs(r *CollectionReport) []string {
	out := []string{}
	for _, p := range r.Probes() {
		out = append(out, p.ID)
	}
	return out
}

// P-20261127-2 「一份注册」回归：注册表契约——单元 id 唯一、全序固定、
// phase 非递减。新取证面必须经本表接入（不许旁路直改 Plan 语义），改序必须
// 连同两份快照一起评审。
func TestStepRegistryContract(t *testing.T) {
	wantIDs := []string{
		"cpu-start", "raw-plan",
		"log-analysis", "platform", "hostinfo", "process-top", "netinfo", "tlsinfo",
		"storage", "inventory", "dsh-summary",
		"profiles", "derived-in-process", "derived-runtime", "derived-client-report",
	}
	if len(collectionSteps) != len(wantIDs) {
		t.Fatalf("registry size = %d, want %d (new step must be registered in its execution position)",
			len(collectionSteps), len(wantIDs))
	}
	seen := map[string]bool{}
	prevPhase := phasePre
	for i, st := range collectionSteps {
		if seen[st.id()] {
			t.Fatalf("duplicate step id %q", st.id())
		}
		seen[st.id()] = true
		if st.id() != wantIDs[i] {
			t.Fatalf("registry[%d] id = %q, want %q (order is behavior — re-pin snapshots+contract together)", i, st.id(), wantIDs[i])
		}
		if st.phase() < prevPhase {
			t.Fatalf("registry[%d] %q phase %d goes backwards (pre<first<main<derived)", i, st.id(), st.phase())
		}
		prevPhase = st.phase()
	}
}

// P-20261127-2 回归钉：CPU stop 的无条件收尾语义（原 collector.go :409-411，
// 现 profilesStep）。shallow + cpu=1 也必须 stop——采样器常开会持续吃开销；
// 若 stop 被搬进 deep 分支，本测试的二次开表即 "already in use" 红。
func TestCPUProfileStopUnconditionalAfterShallowPlan(t *testing.T) {
	dir, now := fixtureDir(t)
	_, err := Plan(context.Background(), Options{
		DataDir: dir, Version: "t", Now: now, Mask: true,
		CPUProfile: true, CPUProfileDuration: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	buf := &limitedBuffer{limit: profileCPUMaxBytes}
	if err := pprof.StartCPUProfile(buf); err != nil {
		t.Fatalf("cpu sampler still running after a shallow cpu=1 plan (stop must be unconditional): %v", err)
	}
	pprof.StopCPUProfile()
}

// 单探针可测（S1 试点单元⑥）：目录清点独立调用
func TestStepInventoryStandalone(t *testing.T) {
	dir, now := fixtureDir(t)
	env := newTestStepEnv(t, dir, now)

	inventoryStep{}.run(env)

	if !strings.Contains(env.board.inventory, "data dir inventory") {
		t.Fatalf("inventory text missing header: %q", env.board.inventory)
	}
	if got := probeIDs(env.report); len(got) != 1 || got[0] != "walk:inventory" {
		t.Fatalf("ledger = %v, want [walk:inventory]", got)
	}
}

// 单探针可测（⑧）：deep+CLI 形态如实 skipped 声明，零档案条目落黑板
func TestStepProfilesStandaloneDeepCLI(t *testing.T) {
	env := newTestStepEnv(t, t.TempDir(), time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local))
	env.opts.Deep = true

	profilesStep{}.run(env)

	if len(env.board.profileEntries) != 0 {
		t.Fatalf("CLI/deep form must not materialize profiles: %d entries", len(env.board.profileEntries))
	}
	got := env.report.Probes()
	if len(got) != 1 || got[0].ID != "profile:*" || got[0].Status != string(ProbeSkipped) {
		t.Fatalf("ledger = %+v, want single profile:* skipped", got)
	}
}
