package diagnostics

import (
	"testing"
	"time"
)

// processinf 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

func TestProcessCPUTrackerWarmupAndDelta(t *testing.T) {
	// 注入差分对：100% 单核（1s 内烧 1 CPU 秒）
	prevRead, prevNow := procCPUSecondsNow, procCPUTracker.nowFunc
	resetTracker := func() {
		procCPUTracker.mu.Lock()
		procCPUTracker.have = false
		procCPUTracker.percent = 0
		procCPUTracker.mu.Unlock()
	}
	resetTracker() // 其它用例可能已把 tracker 送过 warmup（collectProcessSection 先例）
	t.Cleanup(func() {
		procCPUSecondsNow = prevRead
		procCPUTracker.nowFunc = prevNow
		resetTracker()
	})
	now := time.Now()
	cpu := 0.0
	procCPUSecondsNow = func() (float64, bool) { return cpu, true }
	procCPUTracker.nowFunc = func() time.Time { return now }

	pct, warmup := sampleProcessCPUPercent()
	if !warmup || pct != 0 {
		t.Fatalf("first sample must be warmup: pct=%v warmup=%v", pct, warmup)
	}
	cpu = 1.0
	now = now.Add(time.Second)
	pct, warmup = sampleProcessCPUPercent()
	if warmup {
		t.Fatal("second sample must not be warmup")
	}
	if pct < 99 || pct > 101 {
		t.Fatalf("100%% busy window should read ~100, got %v", pct)
	}
	// 四核满载 → 400%（单核归一可 >100）
	cpu = 5.0
	now = now.Add(time.Second)
	if pct := func() float64 { v, _ := sampleProcessCPUPercent(); return v }(); pct < 399 || pct > 401 {
		t.Fatalf("400%% busy window should read ~400, got %v", pct)
	}
}

func TestProcessSampleRealMachine(t *testing.T) {
	// Windows 主力开发机真跑（评审 B4）：本测在 linux/darwin 下同样有意义——
	// 各平台实现至少不崩、字段口径自洽
	p, ok := collectProcessSection()
	if !ok {
		t.Fatalf("process sample failed on %s: %+v", runtimeGOOS(), p)
	}
	if p.Note != "" && p.RSSMB == 0 && p.Threads == 0 && p.Handles == 0 {
		t.Fatalf("process sample all-empty with a note: %+v", p)
	}
	if p.Basis == "" {
		t.Fatal("basis note required (cross-platform semantics disclosure)")
	}
	if p.RSSMB > 0 && p.RSSMB < 1 {
		t.Fatalf("rssMb implausibly small: %v", p.RSSMB)
	}
	if p.CPUPercent < 0 || p.CPUPercent > 10000 {
		t.Fatalf("cpuPercent out of plausible range: %v", p.CPUPercent)
	}
}

func TestProcessCPUSampleFieldsInHostHistory(t *testing.T) {
	pt := &HostHistoryPoint{At: time.Now().Format(time.RFC3339)}
	sampleProcessFields(pt)
	// 三平台都应至少产出 RSS 或 warmup 标记（进程观测跨平台后不再整段缺席）
	if pt.ProcessRSSMB == 0 && !pt.ProcessCPUWarmup && pt.ProcessCPUPercent == 0 {
		t.Fatalf("process fields empty on %s (cross-platform stub broken)", runtimeGOOSForTest())
	}
}

func runtimeGOOSForTest() string { return runtimeGOOS() }

func TestProcessInfoWindowsRealAPICalls(t *testing.T) {
	// 仅 Windows 真跑（主力开发机即 Windows）：psapi/toolhelp/x/sys 三路都通
	if runtimeGOOS() != "windows" {
		t.Skip("windows-only real-API check")
	}
	p, ok := processInstantSample()
	if !ok {
		t.Fatal("windows instant sample failed")
	}
	if p.RSSMB <= 0 {
		t.Fatalf("WorkingSetSize missing: %+v", p)
	}
	if p.Handles <= 0 {
		t.Fatalf("GetProcessHandleCount missing: %+v", p)
	}
	if p.Threads <= 0 {
		t.Fatalf("toolhelp thread count missing: %+v", p)
	}
	secs, okSecs := processCPUSecondsTotal()
	if !okSecs || secs <= 0 {
		t.Fatalf("GetProcessTimes missing: %v %v", secs, okSecs)
	}
	if p.Note != "" {
		t.Fatalf("real windows run should have no failed field: %q", p.Note)
	}
}

func TestProcessInfoLinuxProcParsing(t *testing.T) {
	// /proc 解析纯函数在三平台都可测：构造一个合法 stat 行
	// comm 含空格/括号 → 从最后一个 ')' 后切，utime=fields[11] stime=fields[12]
	line := "1234 (my pro)c) R 1 1 1 1 1 1 1 1 1 1 100 50 1 1 0 0 0 0 0 0"
	_ = line // 直接走 processinfo_linux 的私有解析逻辑无法跨平台调用；
	// 该路径在 linux 分支文件里，Windows 下不编译——其解析正确性由 wsl 门禁
	// （scripts/wsl-verify.sh）跑 GOOS=linux 测试兜底，本仓纪律照旧。
	if runtimeGOOS() == "linux" {
		if _, ok := processCPUSecondsTotal(); !ok {
			t.Fatal("linux: /proc/self/stat must be readable")
		}
	}
}
