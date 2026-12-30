//go:build linux

package diagnostics

import (
	"strconv"
	"strings"
	"sync"
)

// Linux 停顿补采实读 /proc（零子进程、零特权；每个文件独立容错——读不到的
// 字段缺席而非整体失败）

// stallHostPrev 增量前值（跨停顿补采共享：上下文切换 / cgroup 节流 / 整盘
// 扇区。并发面=每次停顿一个补采 goroutine，两次停顿补采重叠时互相竞争前值
// ——增量口径会互相「偷走」对方窗口。停顿事件本身罕见（小时~天级），锁内
// 读改写已把交错面收窄到读改之间；如实注记不追求精确）
var stallHostPrev struct {
	mu         sync.Mutex
	have       bool
	volCtx     int64
	nonVolCtx  int64
	throttledN int64
	throttledU int64
	readSec    int64
	writeSec   int64
}

// stallHostCapturePlatform 采一份宿主现场快照（Linux）
func stallHostCapturePlatform() *StallHostSnapshot {
	snap := &StallHostSnapshot{}
	if s, err := readFileBounded("/proc/loadavg"); err == nil {
		if v := parseLoadAvg(s); len(v) > 0 {
			snap.LoadAvg1 = v[0]
		}
	}
	if s, err := readFileBounded("/proc/pressure/cpu"); err == nil {
		snap.PressureCpu10 = parsePressure(s).SomeAvg10
	}
	if s, err := readFileBounded("/proc/pressure/memory"); err == nil {
		snap.PressureMem10 = parsePressure(s).SomeAvg10
	}
	if s, err := readFileBounded("/proc/pressure/io"); err == nil {
		snap.PressureIO10 = parsePressure(s).SomeAvg10
	}
	if s, err := readFileBounded("/proc/meminfo"); err == nil {
		snap.MemAvailableMB = memAvailableMB(s)
	}
	if ps := readProcStatusRaw(); ps != nil {
		snap.ProcState = ps.State
	}
	read, write, diskOK := diskSectorTotals()

	stallHostPrev.mu.Lock()
	defer stallHostPrev.mu.Unlock()
	vol, nonVol := procCtxSwitches()
	thN, thU, thOK := cgroupThrottleTotals()
	if !stallHostPrev.have {
		snap.Warmup = true
		snap.Note = "first stall capture in this process lifetime — deltas (ctx switches / cgroup throttling / disk) need a previous capture and are omitted"
	} else {
		snap.VoluntaryCtxDelta = maxi64(0, vol-stallHostPrev.volCtx)
		snap.NonvoluntaryCtxDelta = maxi64(0, nonVol-stallHostPrev.nonVolCtx)
		if thOK {
			snap.ThrottledEventsDelta = maxi64(0, thN-stallHostPrev.throttledN)
			snap.ThrottledUSecDelta = maxi64(0, thU-stallHostPrev.throttledU)
		}
		if diskOK {
			snap.DiskReadBytesDelta = maxi64(0, (read-stallHostPrev.readSec)*512)
			snap.DiskWriteBytesDelta = maxi64(0, (write-stallHostPrev.writeSec)*512)
		}
	}
	stallHostPrev.have = true
	stallHostPrev.volCtx, stallHostPrev.nonVolCtx = vol, nonVol
	stallHostPrev.throttledN, stallHostPrev.throttledU = thN, thU
	stallHostPrev.readSec, stallHostPrev.writeSec = read, write
	return snap
}

// memAvailableMB /proc/meminfo 的 MemAvailable（kB → MB）
func memAvailableMB(text string) float64 {
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, _ := strconv.ParseFloat(fields[1], 64)
		return kb / 1024
	}
	return 0
}

// procCtxSwitches 自身 status 的上下文切换累计（读不到=0，增量防御由调用方 max(0,·) 承担）
func procCtxSwitches() (vol, nonVol int64) {
	if ps := readProcStatusRaw(); ps != nil {
		return ps.VoluntaryCtx, ps.NonvoluntaryCtx
	}
	return 0, 0
}

// readProcStatusRaw 复用 host.json 的 status 读取（State/上下文切换字段同源）
func readProcStatusRaw() *ProcStatusSample {
	// readProcStatus 需要 Redactor 只为 wchan 字段——本路径不用 wchan，
	// 传一个丢弃型 Redactor 等价物成本高于复用：直接内联读需要的字段
	text, err := readFileBounded("/proc/self/status")
	if err != nil {
		return nil
	}
	ps := &ProcStatusSample{}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "State":
			// "S (sleeping)" → 只取字母（带括号原文对枚举比较不友好）
			ps.State = strings.TrimSpace(strings.Fields(v + " ")[0])
		case "voluntary_ctxt_switches":
			ps.VoluntaryCtx = int64(atoiSafe(v))
		case "nonvoluntary_ctxt_switches":
			ps.NonvoluntaryCtx = int64(atoiSafe(v))
		}
	}
	return ps
}

// cgroupThrottleTotals cgroup cpu.stat 的 nr_throttled / throttled_usec 累计。
// v2: /sys/fs/cgroup<path>/cpu.stat；v1: /sys/fs/cgroup/cpu<path>/cpu.stat
// （v1 cpu 控制器挂载点随发行版而异，读不到=0 且调用方按缺席处理——不枚举
// mountinfo 找真实挂载点，停顿现场值得快速失败而不是精确）
func cgroupThrottleTotals() (nrThrottled, throttledUSec int64, ok bool) {
	text, err := readFileBounded("/proc/self/cgroup")
	if err != nil {
		return 0, 0, false
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) == 0 {
		return 0, 0, false
	}
	// 逐行找：v2 首行 0::/path；v1 找 cpu 控制器行 N:,...,cpu,...:/path
	for _, line := range lines {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		var statPath string
		switch {
		case parts[0] == "0" && parts[1] == "" && parts[2] != "":
			statPath = "/sys/fs/cgroup" + parts[2] + "/cpu.stat"
		case hasController(parts[1], "cpu"):
			statPath = "/sys/fs/cgroup/cpu" + parts[2] + "/cpu.stat"
		default:
			continue
		}
		if s, err := readFileBounded(statPath); err == nil {
			if n, u, ok := parseCPUStatThrottle(s); ok {
				return n, u, true
			}
		}
	}
	return 0, 0, false
}

// hasController cgroup v1 控制器清单（"cpu,cpuacct" 逗号分隔）含目标控制器
func hasController(list, want string) bool {
	for _, c := range strings.Split(list, ",") {
		if c == want {
			return true
		}
	}
	return false
}

// parseCPUStatThrottle cpu.stat 文本取 nr_throttled / throttled_usec
func parseCPUStatThrottle(text string) (nrThrottled, throttledUSec int64, ok bool) {
	for _, line := range strings.Split(text, "\n") {
		k, v, ok2 := strings.Cut(line, " ")
		if !ok2 {
			continue
		}
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		switch k {
		case "nr_throttled":
			nrThrottled = n
			ok = true
		case "throttled_usec":
			throttledUSec = n
		}
	}
	return nrThrottled, throttledUSec, ok
}

func maxi64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
