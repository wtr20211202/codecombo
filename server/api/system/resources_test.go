package system

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"codecombo/server/filestore"
	"codecombo/server/notification"
	"codecombo/server/sysinfo"
)

// ── 内存资源采样（P-20261212-1，resources.go）──────────────────────────
// 覆盖：resources 载荷成功与失败形状、节流缓存（成功与失败同样占窗、
// single-flight）、memLevelOf 80/90 边界与 env 覆盖；巡检（memwatch.go）：
// levelLatch 内存参数语义、通知形状与键字面量、CC_MEM_WATCH=off 不入账、
// 采样失败计数不动。磁盘参数逐点等价由既有 disk_test.go 原样钉住。

// restoreResourceFns 还原注入点与缓存（测试间互不串扰）
func restoreResourceFns(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		machineFn = sysinfo.MachineMemory
		processFn = sysinfo.ProcessMemory
		resourcesResetForTesting()
	})
	resourcesResetForTesting()
}

// machineSample 造一条健康机器样本（16GB 总量 / 25% 使用）
func machineSample() sysinfo.MachineMem {
	return sysinfo.MachineMem{
		Total:     16 * 1024 * 1024 * 1024,
		Available: 12 * 1024 * 1024 * 1024,
		Source:    "test",
	}
}

// TestResourcesPayloadShape 载荷形状：成功面（process/machine 齐、档位判定、
// privateMB 仅 Windows 注入时出现）与失败面（null + note，缺席不装 0）
func TestResourcesPayloadShape(t *testing.T) {
	restoreResourceFns(t)

	t.Run("success", func(t *testing.T) {
		machineFn = func() (sysinfo.MachineMem, error) { return machineSample(), nil }
		processFn = func() (sysinfo.ProcessMem, error) {
			return sysinfo.ProcessMem{RSS: 512 * 1024 * 1024, Private: 384 * 1024 * 1024}, nil
		}
		p := resourcesSnapshot()
		if p.Process == nil || p.Machine == nil {
			t.Fatalf("process/machine must be present: %+v", p)
		}
		if p.Process.RSSMB != 512 {
			t.Fatalf("rssMB = %v, want 512", p.Process.RSSMB)
		}
		if p.Process.PrivateMB != 384 {
			t.Fatalf("privateMB = %v, want 384", p.Process.PrivateMB)
		}
		if p.Machine.TotalMB != 16*1024 || p.Machine.AvailableMB != 12*1024 || p.Machine.UsedMB != 4*1024 {
			t.Fatalf("machine MB = %+v", p.Machine)
		}
		if p.Machine.UsedPercent != 25 {
			t.Fatalf("usedPercent = %v, want 25", p.Machine.UsedPercent)
		}
		if p.Machine.Level != "ok" {
			t.Fatalf("level = %q, want ok", p.Machine.Level)
		}
		if _, err := time.Parse(time.RFC3339, p.SampledAt); err != nil {
			t.Fatalf("sampledAt not RFC3339: %q", p.SampledAt)
		}
		if p.Note != "" {
			t.Fatalf("note = %q, want empty on success", p.Note)
		}
	})

	t.Run("failure yields nulls with note (absence is not zero)", func(t *testing.T) {
		resourcesResetForTesting() // 上一子测的成功样本仍在新鲜窗，先清缓存
		machineFn = func() (sysinfo.MachineMem, error) { return sysinfo.MachineMem{}, errors.New("boom-machine") }
		processFn = func() (sysinfo.ProcessMem, error) { return sysinfo.ProcessMem{}, errors.New("boom-process") }
		p := resourcesSnapshot()
		if p.Process != nil || p.Machine != nil {
			t.Fatalf("failed sample must be nulls: %+v", p)
		}
		if !strings.Contains(p.Note, "process: boom-process") || !strings.Contains(p.Note, "machine: boom-machine") {
			t.Fatalf("note = %q, want both leg errors", p.Note)
		}
	})
}

// TestResourcesThrottleCache 节流缓存：同窗复用同一次采样（成功与失败同样
// 占窗——负缓存，窗口过后才重试）
func TestResourcesThrottleCache(t *testing.T) {
	restoreResourceFns(t)

	t.Run("fresh window reuses sample", func(t *testing.T) {
		var calls atomic.Int32
		machineFn = func() (sysinfo.MachineMem, error) {
			calls.Add(1)
			return machineSample(), nil
		}
		processFn = func() (sysinfo.ProcessMem, error) { return sysinfo.ProcessMem{RSS: 1}, nil }
		first := resourcesSnapshot()
		second := resourcesSnapshot()
		if calls.Load() != 1 {
			t.Fatalf("machine sampled %d times in fresh window, want 1", calls.Load())
		}
		if first.Process == nil || second.Process == nil || first.Process.RSSMB != second.Process.RSSMB {
			t.Fatal("second read must reuse first sample within fresh window")
		}
	})

	t.Run("failure occupies the window (negative cache)", func(t *testing.T) {
		resourcesResetForTesting() // 上一子测的成功样本仍在新鲜窗，先清缓存
		var calls atomic.Int32
		machineFn = func() (sysinfo.MachineMem, error) {
			calls.Add(1)
			return sysinfo.MachineMem{}, errors.New("still broken")
		}
		processFn = func() (sysinfo.ProcessMem, error) { return sysinfo.ProcessMem{RSS: 1}, nil }
		p1 := resourcesSnapshot()
		p2 := resourcesSnapshot()
		if calls.Load() != 1 {
			t.Fatalf("machine sampled %d times after failure in fresh window, want 1", calls.Load())
		}
		if p1.Machine != nil || p2.Machine != nil {
			t.Fatal("failed sample must stay null within window")
		}
	})
}

// TestResourcesSingleFlight 并发同窗请求共用同一次采样（持锁采样 single-flight）
func TestResourcesSingleFlight(t *testing.T) {
	restoreResourceFns(t)
	var calls atomic.Int32
	release := make(chan struct{})
	machineFn = func() (sysinfo.MachineMem, error) {
		calls.Add(1)
		<-release // 拖住首个采样，放后续请求进锁排队
		return machineSample(), nil
	}
	processFn = func() (sysinfo.ProcessMem, error) { return sysinfo.ProcessMem{RSS: 1}, nil }

	const n = 8
	var wg sync.WaitGroup
	payloads := make([]resourcesPayload, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payloads[i] = resourcesSnapshot()
		}(i)
	}
	// 首个采样进入后放行
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("concurrent readers sampled %d times, want 1 (single-flight)", calls.Load())
	}
	for i, p := range payloads {
		if p.Machine == nil || p.Machine.TotalMB != 16*1024 {
			t.Fatalf("payload[%d] missing shared machine sample: %+v", i, p)
		}
	}
}

// TestMemLevelOf 档位判定与阈值常量（>80 warn、>90 crit，边界值属低档；
// env 覆盖生效、非法值回落默认）
func TestMemLevelOf(t *testing.T) {
	cases := map[float64]string{
		0: "ok", 80: "ok", 80.1: "warn", 85: "warn", 90: "warn", 90.1: "crit", 100: "crit",
	}
	for pct, want := range cases {
		if got := memLevelOf(pct); got != want {
			t.Fatalf("memLevelOf(%v) = %q, want %q", pct, got, want)
		}
	}

	t.Run("env override", func(t *testing.T) {
		t.Setenv("CC_MEM_WARN_PERCENT", "50")
		t.Setenv("CC_MEM_CRIT_PERCENT", "75")
		if got := memLevelOf(60); got != "warn" {
			t.Fatalf("memLevelOf(60) with 50/75 = %q, want warn", got)
		}
		if got := memLevelOf(80); got != "crit" {
			t.Fatalf("memLevelOf(80) with 50/75 = %q, want crit", got)
		}
	})

	t.Run("invalid env falls back to defaults", func(t *testing.T) {
		t.Setenv("CC_MEM_WARN_PERCENT", "not-a-number")
		t.Setenv("CC_MEM_CRIT_PERCENT", "150")
		if got := memLevelOf(85); got != "warn" {
			t.Fatalf("memLevelOf(85) with invalid env = %q, want warn (defaults)", got)
		}
	})

	t.Run("absurd warn>=crit clamps warn below crit", func(t *testing.T) {
		t.Setenv("CC_MEM_WARN_PERCENT", "95")
		t.Setenv("CC_MEM_CRIT_PERCENT", "90")
		// warn 钳到 89：85 仍 ok，89.5 warn
		if got := memLevelOf(85); got != "ok" {
			t.Fatalf("memLevelOf(85) = %q, want ok", got)
		}
		if got := memLevelOf(89.5); got != "warn" {
			t.Fatalf("memLevelOf(89.5) = %q, want warn", got)
		}
	})
}

// TestInstanceHealth_Resources 健康端点含 resources 分组（真机采集面——
// Windows 测试机上 process 必有 RSS；machine 同样必有 GlobalMemoryStatusEx）
func TestInstanceHealth_Resources(t *testing.T) {
	seedAuditStore(t, filestore.New(t.TempDir()))
	resourcesResetForTesting()
	t.Cleanup(resourcesResetForTesting)

	w := httptest.NewRecorder()
	healthRouter().ServeHTTP(w, httptest.NewRequest("GET", "/api/system/health", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	var raw struct {
		Resources resourcesPayload `json:"resources"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("response not json: %v", err)
	}
	if raw.Resources.Process == nil || raw.Resources.Process.RSSMB <= 0 {
		t.Fatalf("live process must report rssMB > 0, got %+v", raw.Resources.Process)
	}
	if raw.Resources.Machine == nil || raw.Resources.Machine.TotalMB <= 0 {
		t.Fatalf("machine memory must be present on windows, got %+v", raw.Resources.Machine)
	}
	if raw.Resources.Machine.Level != memLevelOf(raw.Resources.Machine.UsedPercent) {
		t.Fatalf("level %q disagrees with percent %v", raw.Resources.Machine.Level, raw.Resources.Machine.UsedPercent)
	}
}

// ── levelLatch 内存参数（confirm 2 / 回落带 5）─────────────────────────

// TestLevelLatchMemConfirm 内存参数：warn 连续 2 点才报，中断即断连续计数
func TestLevelLatchMemConfirm(t *testing.T) {
	l := newLevelLatch(memWatchConfirm, 75.0)
	if lvl := l.observe("m", 85, "warn"); lvl != "" {
		t.Fatalf("first warn point must not notify, got %q", lvl)
	}
	if lvl := l.observe("m", 86, "warn"); lvl != "warn" {
		t.Fatalf("second consecutive warn point must notify, got %q", lvl)
	}
	// 已报同档：静默
	if lvl := l.observe("m", 87, "warn"); lvl != "" {
		t.Fatalf("same-level patrol re-notified: %q", lvl)
	}
}

// TestLevelLatchCritImmediate 越 crit 线即时入账（首个点即报，不受 confirm 拖延）
func TestLevelLatchCritImmediate(t *testing.T) {
	l := newLevelLatch(memWatchConfirm, 75.0)
	if lvl := l.observe("m", 95, "crit"); lvl != "crit" {
		t.Fatalf("first crit point must notify immediately, got %q", lvl)
	}
	// warn→crit 升级即时再报
	l2 := newLevelLatch(memWatchConfirm, 75.0)
	_ = l2.observe("m", 85, "warn")
	_ = l2.observe("m", 86, "warn") // warn 入账
	if lvl := l2.observe("m", 95, "crit"); lvl != "crit" {
		t.Fatalf("warn→crit escalation must notify, got %q", lvl)
	}
}

// TestLevelLatchRearmBand 回落带：warn 线下但 ≥75% 不重新武装；≤75% 连续
// 2 点才重新武装；重新武装后再跨再报
func TestLevelLatchRearmBand(t *testing.T) {
	l := newLevelLatch(memWatchConfirm, 75.0)
	_ = l.observe("m", 85, "warn")
	_ = l.observe("m", 86, "warn") // 入账 warn

	// 回落带内（78%）抖动：不重新武装
	_ = l.observe("m", 78, "ok")
	_ = l.observe("m", 82, "warn") // 仍在已报态：静默
	if lvl := l.observe("m", 88, "warn"); lvl != "" {
		t.Fatalf("band oscillation must not re-notify, got %q", lvl)
	}

	// 回落到 ≤75% 连续 2 点：重新武装
	if lvl := l.observe("m", 74, "ok"); lvl != "" {
		t.Fatalf("recovery point must not notify, got %q", lvl)
	}
	if lvl := l.observe("m", 70, "ok"); lvl != "" {
		t.Fatalf("recovery point must not notify, got %q", lvl)
	}
	// 重新武装后再跨 warn：仅第 2 点报（confirm 重新起算）
	if lvl := l.observe("m", 85, "warn"); lvl != "" {
		t.Fatalf("first warn after re-arm needs confirm, got %q", lvl)
	}
	if lvl := l.observe("m", 86, "warn"); lvl != "warn" {
		t.Fatalf("re-armed crossing must notify, got %q", lvl)
	}
}

// TestLevelLatchSampleFailureCounters 采样失败=本轮跳过、计数不动：
// 越线计数 1 与回落计数 1 都在跳点后保持
func TestLevelLatchSampleFailureCounters(t *testing.T) {
	l := newLevelLatch(memWatchConfirm, 75.0)
	_ = l.observe("m", 85, "warn") // pending=1
	// —— 采样失败轮：不调 observe，pending 保持 ——
	if lvl := l.observe("m", 86, "warn"); lvl != "warn" {
		t.Fatalf("pending count must survive a skipped round, got %q", lvl)
	}

	// 已报后回落计数同样保持
	l2 := newLevelLatch(memWatchConfirm, 75.0)
	_ = l2.observe("m", 85, "warn")
	_ = l2.observe("m", 86, "warn")
	_ = l2.observe("m", 70, "ok") // recover=1
	// —— 采样失败轮 ——
	if _, notified := l2.notified["m"]; !notified {
		t.Fatal("notified state must survive a skipped round")
	}
	if lvl := l2.observe("m", 72, "ok"); lvl != "" {
		t.Fatalf("recover count must survive a skipped round: %q", lvl)
	}
	if _, notified := l2.notified["m"]; notified {
		t.Fatal("latch must re-arm after two consecutive below-line points")
	}
}

// TestLevelLatchReset Stop→Start 循环不携带旧档位
func TestLevelLatchReset(t *testing.T) {
	l := newLevelLatch(memWatchConfirm, 75.0)
	_ = l.observe("m", 85, "warn")
	_ = l.observe("m", 86, "warn")
	l.reset()
	if lvl := l.observe("m", 85, "warn"); lvl != "" {
		t.Fatalf("after reset first warn point needs confirm again, got %q", lvl)
	}
}

// ── memwatch 巡检与通知 ────────────────────────────────────────────────

// machSample 造一条指定档位的整机水位（level 与 pct 必须一致——巡检用
// payload.Machine.Level 判定）
func machSample(pct float64) resourcesPayload {
	level := "ok"
	switch {
	case pct > 90:
		level = "crit"
	case pct > 80:
		level = "warn"
	}
	totalMB := uint64(16000)
	return resourcesPayload{
		Process:   &resourcesProcess{RSSMB: 36},
		Machine:   &resourcesMachine{TotalMB: totalMB, AvailableMB: totalMB - uint64(pct*160), UsedMB: uint64(pct * 160), UsedPercent: pct, Level: level},
		SampledAt: "2026-12-19T00:00:00Z",
	}
}

// TestMemWatchConfirmAndNotify 巡检链路：确认 2 点入账、采样失败跳过、
// 回落带防刷屏、crit 即时
func TestMemWatchConfirmAndNotify(t *testing.T) {
	add, got := collectAdd()
	cur := machSample(85)
	w := newMemWatchdog(func() resourcesPayload { return cur }, add)
	if !memWatchEnabled() {
		t.Setenv("CC_MEM_WATCH", "")
	}

	w.patrol() // 首点 warn：确认中，不报
	if n := len(*got); n != 0 {
		t.Fatalf("first confirmed point must not notify: %d", n)
	}
	w.patrol() // 第二点：入账
	if n := len(*got); n != 1 {
		t.Fatalf("second consecutive warn point must notify: %d", n)
	}
	w.patrol() // 同档：静默
	if n := len(*got); n != 1 {
		t.Fatalf("same-level patrol re-notified: %d", n)
	}

	cur = machSample(95)
	w.patrol() // 升档 crit：即时再报
	if n := len(*got); n != 2 {
		t.Fatalf("escalation to crit not notified: %d", n)
	}

	cur = machSample(78) // 回落带内（75~80）：不重新武装
	w.patrol()
	cur = machSample(85)
	w.patrol()
	if n := len(*got); n != 2 {
		t.Fatalf("band oscillation must not re-notify: %d", n)
	}

	cur = machSample(70) // ≤75% 连续 2 点重新武装
	w.patrol()
	cur = machSample(74)
	w.patrol()
	cur = machSample(85)
	w.patrol() // 重新武装后首点：确认中
	if n := len(*got); n != 2 {
		t.Fatalf("first warn after re-arm must wait for confirm: %d", n)
	}
	w.patrol()
	if n := len(*got); n != 3 {
		t.Fatalf("re-armed crossing must notify: %d", n)
	}
}

// TestMemWatchSampleFailureSkips 采样失败（machine null）= 本轮跳过、计数不动
func TestMemWatchSampleFailureSkips(t *testing.T) {
	add, got := collectAdd()
	cur := machSample(85)
	failed := resourcesPayload{Note: "machine: boom", SampledAt: "2026-12-19T00:00:00Z"}
	i := 0
	steps := []resourcesPayload{cur, failed, cur}
	w := newMemWatchdog(func() resourcesPayload {
		s := steps[i%len(steps)]
		i++
		return s
	}, add)

	w.patrol() // pending=1
	w.patrol() // 失败轮：跳过、计数不动
	w.patrol() // 第二个有效点：入账
	if n := len(*got); n != 1 {
		t.Fatalf("pending count must survive failed round then notify: %d", n)
	}
}

// TestMemWatchDisabled CC_MEM_WATCH=off 关闭内存巡检入账
func TestMemWatchDisabled(t *testing.T) {
	t.Setenv("CC_MEM_WATCH", "off")
	add, got := collectAdd()
	w := newMemWatchdog(func() resourcesPayload { return machSample(95) }, add)
	w.patrol()
	w.patrol()
	if n := len(*got); n != 0 {
		t.Fatalf("CC_MEM_WATCH=off must not notify: %d", n)
	}
}

// TestMemWatchNotificationShape 通知形状：Category system + 类型随档位 +
// titleKey/bodyKey 走 monitor.memory.notify.* 模板（键字面量钉死——
// check:i18n 只查 t() 静态引用，两边同时漏键 CI 仍绿，Go 侧字面量兜住）+
// 中文兜底标题 + 语言中立明细（pct/free/total 三参）
func TestMemWatchNotificationShape(t *testing.T) {
	sample := machSample(95)
	n := memNotification(sample.Machine, "crit")
	if n.Category != notification.CategorySystem {
		t.Fatalf("category = %q, want %q", n.Category, notification.CategorySystem)
	}
	if n.Type != "error" {
		t.Fatalf("type = %q, want error (crit level)", n.Type)
	}
	if n.TitleKey != "monitor.memory.notify.crit" {
		t.Fatalf("titleKey = %q", n.TitleKey)
	}
	if n.BodyKey != "monitor.memory.notify.critBody" {
		t.Fatalf("bodyKey = %q", n.BodyKey)
	}
	if n.Title != "内存告急" {
		t.Fatalf("chinese fallback title = %q", n.Title)
	}
	if !strings.Contains(n.Body, "used 95.0%") || !strings.Contains(n.Body, "total") {
		t.Fatalf("language-neutral body = %q", n.Body)
	}
	if n.MsgParams["pct"] != "95.0%" {
		t.Fatalf("msgParams pct = %v", n.MsgParams["pct"])
	}
	if n.MsgParams["total"] == "" || n.MsgParams["free"] == "" {
		t.Fatalf("msgParams free/total must be present: %+v", n.MsgParams)
	}

	// warn 档是 warning 级 + warn 键
	nw := memNotification(machSample(85).Machine, "warn")
	if nw.Type != "warning" {
		t.Fatalf("warn-level type = %q, want warning", nw.Type)
	}
	if nw.TitleKey != "monitor.memory.notify.warn" || nw.BodyKey != "monitor.memory.notify.warnBody" {
		t.Fatalf("warn keys = %q / %q", nw.TitleKey, nw.BodyKey)
	}
	if nw.Title != "内存水位超 80%" {
		t.Fatalf("warn fallback title = %q", nw.Title)
	}
}
