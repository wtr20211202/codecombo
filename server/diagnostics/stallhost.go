package diagnostics

import (
	"strings"
	"time"
)

// 停顿后宿主现场（P-20261223-8 S2）：看门狗判定停顿（wall delta ≥2s）后，在
// tick goroutine **之外**立即补采一份宿主快照挂进 StallRecord。
//
// 为什么只能是「事后现场」：进程整体冻结期间无代码可执行，「停顿那一刻」物理
// 上采不到——恢复 tick 能记下 stall 本身（run() 的 stall 分支），补采只能发生在
// 「检测到停顿后的第一时刻」。这份现场回答的是「停顿刚结束时宿主什么样」：
// loadavg / PSI 是否同步抬升（宿主/虚拟机级停顿的旁证）、可用内存、自身
// status 的上下文切换增量、cgroup 节流增量、距上次补采的磁盘增量。
//
// 纪律：
//   - 补采在独立 goroutine（评审建议①：tick 触发延迟本身是被测对象，补采不得
//     拖长 tick——500ms 上限由 runDeadline 收口，失败如实留 CaptureFailed）；
//   - 请求面重叠摘要在补采 goroutine 内延后 stallOverlapSettle 再扫：检测 tick
//     即恢复 tick，此刻停顿窗口内被冻结的在途请求还没有完成记账，立即扫请求环
//     必然空手；settle 窗给它们留出完成入环的时间（环只收 ≥1s/5xx/panic——
//     停顿里卡住的请求几乎必然 ≥1s，天然在这个可视面内）；
//   - 内存环覆盖式写入（32 条）可能在 settle 窗内挤掉本条——回填前按 StartedAt
//     复核，不匹配即放弃（宁缺毋错挂）。

const (
	// stallOverlapSettle 请求环重叠扫描前的等待窗默认值（给被冻结的在途请求
	// 留完成记账时间；实际生效值走 stallOverlapSettleVar——测试可压缩）
	stallOverlapSettle = 2 * time.Second
)

var (
	// stallCaptureBudget 宿主现场补采上限（/proc 读本身有 readFileBounded 兜底，
	// 本上限防「停顿刚结束又立刻冻结」的二次冻结把补采 goroutine 无限拖住；
	// var 仅为测试可注入短预算钉住超时语义）
	stallCaptureBudget = 500 * time.Millisecond
	// stallOverlapSettleVar 重叠扫描等待窗（测试注入 0 避免真睡默认窗）
	stallOverlapSettleVar = stallOverlapSettle
)

// StallHostSnapshot 检测到停顿后的第一时刻宿主现场（state/stalls.json 条目的
// host 段）。字段缺失语义：增量字段（*Delta）在首次补采（无前值）或对应源
// 缺席（PSI 未开/cgroup v1 无 cpu.stat 路径）时为 0 且 Warmup/Note 注明——
// 0 不是「没有压力」。
type StallHostSnapshot struct {
	// CapturedAt 补采时刻（RFC3339；StartedAt+DurationMS 之后毫秒级）
	CapturedAt string `json:"capturedAt"`
	// CaptureMS 补采自身耗时（被诊断的故障不该被采集放大——耗时进账）
	CaptureMS int64 `json:"captureMs,omitempty"`
	// CaptureFailed 非空 = 补采未完成缘由（500ms 预算耗尽 / 非 Linux 平台）；
	// 其余字段此时不可信，按缺席处理
	CaptureFailed string `json:"captureFailed,omitempty"`
	// LoadAvg1 / PSI 现场负载与压力（口径同 host-history 采样点）
	LoadAvg1      float64 `json:"loadAvg1,omitempty"`
	PressureCpu10 float64 `json:"pressureCpuAvg10,omitempty"`
	PressureMem10 float64 `json:"pressureMemAvg10,omitempty"`
	PressureIO10  float64 `json:"pressureIoAvg10,omitempty"`
	// MemAvailableMB 宿主可用内存（/proc/meminfo MemAvailable）
	MemAvailableMB float64 `json:"memAvailableMb,omitempty"`
	// ProcState 本进程 status 的 State（R/S/D/Z；D=不可中断 IO 等待的直接证据）
	ProcState string `json:"procState,omitempty"`
	// 上下文切换增量（距上次停顿补采；首次 Warmup=true 无值）
	VoluntaryCtxDelta    int64 `json:"voluntaryCtxDelta,omitempty"`
	NonvoluntaryCtxDelta int64 `json:"nonvoluntaryCtxDelta,omitempty"`
	// cgroup cpu.stat 节流增量（nr_throttled 次数 / throttled_usec 微秒；
	// CPU 配额打满的旁证）
	ThrottledEventsDelta int64 `json:"throttledEventsDelta,omitempty"`
	ThrottledUSecDelta   int64 `json:"throttledUSecDelta,omitempty"`
	// 距上次补采的物理整盘读写增量（字节；口径同 host-history 的只数物理整盘）
	DiskReadBytesDelta  int64 `json:"diskReadBytesDelta,omitempty"`
	DiskWriteBytesDelta int64 `json:"diskWriteBytesDelta,omitempty"`
	// Warmup 首次补采：增量字段全部缺席（没有前值可比）
	Warmup bool   `json:"warmup,omitempty"`
	Note   string `json:"note,omitempty"`
}

// StallOverlapSummary 与停顿窗口重叠的请求面摘要（请求环只留 ≥1s/5xx/panic，
// 本摘要 therefore 只覆盖「值得看的」那一小片请求——不是全量在途面）。
type StallOverlapSummary struct {
	// Count 请求环内与 [stallStart, stallEnd] 时间重叠的条目数
	Count int `json:"count"`
	// MaxDurationMS 其中最长一条的端到端耗时
	MaxDurationMS int64 `json:"maxDurationMs,omitempty"`
	// Routes 去重后的路由模板（≤5 条，字典序；unmatched 照 reqring 口径）
	Routes []string `json:"routes,omitempty"`
	// SampledAt 扫描时刻（检测 tick + settle 窗之后——更晚完成的请求不在内）
	SampledAt string `json:"sampledAt"`
}

// stallHostCaptureFn 平台补采函数注入点（linux 实读 /proc；其它平台如实注明
// 缺席缘由；单测换桩免平台耦合）
var stallHostCaptureFn = stallHostCapturePlatform

// captureStallContext 补采编排：宿主现场（500ms 上限）→ settle 窗 → 请求环
// 重叠扫描 → 回填内存环最后一条 stall（StartedAt 复核防挤掉后错挂）。
// 在看门狗 run() 的 stall 分支以 goroutine 启动——tick goroutine 只付一次
// go 语句的成本，触发延迟不被补采污染。
func (w *watchdog) captureStallContext(rec StallRecord, winStart, winEnd time.Time) {
	host, _ := captureStallHostSnapshot()
	w.mu.Lock()
	if n := len(w.stalls); n > 0 && w.stalls[n-1].StartedAt == rec.StartedAt {
		w.stalls[n-1].Host = host
	}
	w.mu.Unlock()

	time.Sleep(stallOverlapSettleVar)
	overlap := summarizeRequestsOverlapping(winStart, winEnd)
	w.mu.Lock()
	if n := len(w.stalls); n > 0 && w.stalls[n-1].StartedAt == rec.StartedAt {
		w.stalls[n-1].Overlap = overlap
	}
	w.mu.Unlock()
}

// captureStallHostSnapshot 补采宿主现场（500ms 上限；超时/失败返回带
// CaptureFailed 的占位快照——「采不到」本身也是证据，绝不静默缺席）
func captureStallHostSnapshot() (*StallHostSnapshot, error) {
	start := time.Now()
	snap, err := runDeadline(start.Add(stallCaptureBudget), func() *StallHostSnapshot {
		return stallHostCaptureFn()
	})
	elapsed := time.Since(start).Milliseconds()
	if err { // 500ms 预算耗尽
		return &StallHostSnapshot{
			CapturedAt:    start.Format(time.RFC3339Nano),
			CaptureMS:     elapsed,
			CaptureFailed: "host snapshot exceeded its 500ms budget (process froze again right after the stall, or a /proc read hung) — fields omitted on purpose",
		}, nil
	}
	if snap == nil {
		return nil, nil
	}
	snap.CapturedAt = start.Format(time.RFC3339Nano)
	snap.CaptureMS = elapsed
	return snap, nil
}

// summarizeRequestsOverlapping 请求环重叠摘要（winEnd 之后 stallOverlapSettle
// 内完成的请求也会被计入——settle 等待发生在调用前）
func summarizeRequestsOverlapping(winStart, winEnd time.Time) *StallOverlapSummary {
	recs := requestsOverlapping(winStart, winEnd)
	if len(recs) == 0 {
		return nil
	}
	sum := &StallOverlapSummary{Count: len(recs), SampledAt: time.Now().Format(time.RFC3339Nano)}
	seen := map[string]bool{}
	for _, r := range recs {
		if r.DurationMS > sum.MaxDurationMS {
			sum.MaxDurationMS = r.DurationMS
		}
		if !seen[r.Route] && len(sum.Routes) < 5 {
			seen[r.Route] = true
			sum.Routes = append(sum.Routes, r.Route)
		}
	}
	return sum
}

// stallHint 停顿归类提示（stalls.txt 逐条附一行）：把「这次排障里靠旁证人工
// 推断」的判定规则内建——suspend 归宿主挂起；stall 按 PSI/在途面分叉。
func stallHint(s StallRecord) string {
	// ProcState 容忍 "S" 与 "S (sleeping)" 两种形态（读侧已截首词，写侧兜底）
	stateLetter := ""
	if s.Host != nil && s.Host.ProcState != "" {
		if f := strings.Fields(s.Host.ProcState); len(f) > 0 {
			stateLetter = f[0]
		}
	}
	switch {
	case s.Suspect == "suspend":
		return "hint: wall clock advanced while the monotonic clock stood still — the whole process was " +
			"suspended; suspect a host/VM-level pause (宿主/虚拟机级挂起，查宿主日志而非本进程)"
	case s.Suspect == "stall" && s.Host != nil && s.Host.PressureIO10 >= 10 && s.InflightAtEnd == 0:
		return "hint: in-process stall with goroutines idle while host IO pressure was elevated " +
			"(PSI io avg10 >=10%) — the IO pressure likely came from outside this process; " +
			"suspect host/VM-level storage contention (宿主/虚拟机级 IO 竞争)"
	case s.Suspect == "stall" && s.InflightAtEnd >= 5:
		return "hint: in-process stall with multiple requests in flight — goroutine dump (if captured) " +
			"shows where they were blocked; check collection-report.logWrite for disk-side evidence"
	case s.Suspect == "stall" && stateLetter != "" && stateLetter != "S" && stateLetter != "R":
		return "hint: process state at stall-recovery was " + s.Host.ProcState +
			" (D = uninterruptible IO wait) — check host.json mounts for a hung storage path"
	default:
		return "hint: cross-check host-history.json points around this window (PSI/disk deltas) and " +
			"state/goroutine-stalls-*.txt (if any) for the blocking site"
	}
}
