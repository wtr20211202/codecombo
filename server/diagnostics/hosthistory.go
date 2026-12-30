package diagnostics

import (
	"encoding/json"
	"sync"
	"time"

	"codecombo/server/metrics"
)

// 宿主时序环（P-20261124-1 S3①b）：state/host-history.json 每 10s 采一次
// loadavg / PSI avg10 / diskstats 增量 / in-flight / 日志写耗时，1 小时 360 点
// 环形——单点 host.json 只能回答「此刻如何」，卡顿复盘需要「什么时候开始变」。
//
// P-20261126-3 S2 起三平台全启：Linux 采 /proc 宿主面；Windows/mac 采进程
// CPU%/RSS（此前「非 Linux 整段 skipped」让主力 Windows 机对自身进程退化一
// 无所知——进程自观测跨平台后不再 skipped，/proc-only 字段用既有 skippedFields
// 列出，不另造机制）。
//
// 生命周期与纪律：
//   - Start/Stop 由 app 组合根拉起；CLI 采集进程不启动（导出写 skipped）；
//   - Linux 只读 /proc，不 spawn df/iostat（避免又一次「探针自己卡死」）；
//     mac 进程面走一次 ps best-effort（2s 超时，失败只丢该点字段）；
//   - 采样不持锁读、只锁追加、不写盘；首点 baselineWarmup=true（磁盘/CPU 增量
//     需要前值，首点没有）。

const (
	// hostHistoryInterval 采样间隔
	hostHistoryInterval = 10 * time.Second
	// hostHistoryCapacity 1 小时点数（360 × 10s）
	hostHistoryCapacity = 360
	// hostHistoryLongInterval 粗粒度长环聚合窗（P-20261223-8 S7：每
	// coarsePerLong 个细环点聚合成 1 个粗环点）
	hostHistoryLongInterval = time.Minute
	// coarsePerLong 一个粗环点聚合的细环点数（60s / 10s）
	coarsePerLong = 6
	// hostHistoryLongCapacity 24 小时点数（1440 × 60s）——跨重启留存的长视野；
	// 内存 ≈ 1440 × 小结构，约 0.5MB 量级（自动快照带其紧凑段，盘上预算
	// 对 10MB × 3 份的挤压可忽略）
	hostHistoryLongCapacity = 1440
)

// HostHistoryPoint 单个采样点（缺失字段 omitempty）
type HostHistoryPoint struct {
	At            string  `json:"at"`
	LoadAvg1      float64 `json:"loadAvg1,omitempty"`
	PressureCPU10 float64 `json:"pressureCpuAvg10,omitempty"`
	PressureMem10 float64 `json:"pressureMemAvg10,omitempty"`
	PressureIO10  float64 `json:"pressureIoAvg10,omitempty"`
	// PSI 60/300 长窗（P-20261223-8 S1a：短窗看脉冲、长窗看持续——持续抬升
	// 是宿主级瓶颈的第一信号）
	PressureCPU60  float64 `json:"pressureCpuAvg60,omitempty"`
	PressureMem60  float64 `json:"pressureMemAvg60,omitempty"`
	PressureIO60   float64 `json:"pressureIoAvg60,omitempty"`
	PressureCPU300 float64 `json:"pressureCpuAvg300,omitempty"`
	PressureMem300 float64 `json:"pressureMemAvg300,omitempty"`
	PressureIO300  float64 `json:"pressureIoAvg300,omitempty"`
	DiskReadBytes  int64   `json:"diskReadBytesDelta,omitempty"`
	DiskWriteBytes int64   `json:"diskWriteBytesDelta,omitempty"`
	// 磁盘吞吐/延迟/忙占比（P-20261223-8 S1a，Linux /proc-only）：readMs/
	// writeMs 列此前被丢弃、时序环只有字节增量——「每次读写盘多久」从此有
	// 区间时序。延迟=Δms/Δ完成数（方向无 IO 时缺席——0 会被误读成「极快」）；
	// utilPct=ΔioTicks/采样间隔（钳 100）；MBps 按标称间隔折算（停顿追点
	// 的墙钟偏大间隔按低估处理，见 Note）
	DiskReadMBps       float64 `json:"diskReadMBps,omitempty"`
	DiskWriteMBps      float64 `json:"diskWriteMBps,omitempty"`
	DiskReadLatencyMS  float64 `json:"diskReadLatencyMs,omitempty"`
	DiskWriteLatencyMS float64 `json:"diskWriteLatencyMs,omitempty"`
	DiskUtilPct        float64 `json:"diskUtilPct,omitempty"`
	// cgroup CPU 节流增量（P-20261223-8 S1a：nr_throttled 次数/throttled_usec
	// 微秒；CPU 配额打满的区间证据；cgroup v1 缺 cpu.stat 时缺席）
	CgroupThrottledEventsDelta int64 `json:"cgroupThrottledEventsDelta,omitempty"`
	CgroupThrottledUSecDelta   int64 `json:"cgroupThrottledUSecDelta,omitempty"`
	Inflight                   int   `json:"inflight"`
	LogWriteMaxMS              int64 `json:"logWriteMaxMs,omitempty"`
	// LogWriteP95MS 本采样区间内日志写耗时的 95 分位（P-20261223-8 S1b：数据
	// 源是 logwrite 慢样本流〔只含 ≥10ms 样本〕；与 LogWriteMaxMS 同窗的区间
	// 值，不再是「启动以来的累计最大值」）
	LogWriteP95MS   int64 `json:"logWriteP95Ms,omitempty"`
	LogWriteSamples int64 `json:"logWriteSamples,omitempty"`
	// 进程自观测（P-20261126-3 S2，三平台）：CPU% 是采样间隔差分（单核归一，
	// 可 >100；darwin 用 ps 衰减均值，口径差异见 Note）；RSS 是进程常驻内存
	ProcessCPUPercent float64 `json:"processCpuPercent,omitempty"`
	ProcessRSSMB      float64 `json:"processRssMb,omitempty"`
	// ProcessCPUWarmup CPU% 差分首点（无前值基准）
	ProcessCPUWarmup bool `json:"processCpuWarmup,omitempty"`
	BaselineWarmup   bool `json:"baselineWarmup,omitempty"`
}

// HostHistory state/host-history.json 的结构
type HostHistory struct {
	GeneratedAt   string             `json:"generatedAt"`
	Status        string             `json:"status"` // ok | skipped
	Reason        string             `json:"reason,omitempty"`
	IntervalMS    int64              `json:"intervalMs,omitempty"`
	Capacity      int                `json:"capacity,omitempty"`
	Count         int                `json:"count"`
	Points        []HostHistoryPoint `json:"points"`
	SkippedFields []string           `json:"skippedFields,omitempty"`
	Note          string             `json:"note"`
}

type hostHistory struct {
	stop chan struct{}
	done chan struct{}
	mu   sync.Mutex
	pts  []HostHistoryPoint
	// coarse 粗粒度长环（P-20261223-8 S7）：每 coarsePerLong 个细环点聚合 1 点，
	// 24h 视野——自动快照带其紧凑段，崩溃后「重启前那几个小时」不再只靠
	// 访问日志反推。同一采样器同一线程产出（细环不变，无第二套 /proc 读取）
	coarse []HostHistoryPoint
	// fineSinceCoarse 当前聚合窗内攒的细环点（满 coarsePerLong 个即聚合出粗点）
	fineSinceCoarse []HostHistoryPoint
	// lastFineAt 上一个细环点时刻（S1b 日志写区间统计的窗起点；零值=首点无区间）
	lastFineAt time.Time
}

var hostHistoryState struct {
	mu sync.Mutex
	h  *hostHistory
}

// StartHostHistory 启动采样（幂等）
func StartHostHistory() {
	hostHistoryState.mu.Lock()
	defer hostHistoryState.mu.Unlock()
	if hostHistoryState.h != nil {
		return
	}
	h := &hostHistory{stop: make(chan struct{}), done: make(chan struct{})}
	hostHistoryState.h = h
	go h.run()
}

// StopHostHistory 停止采样（幂等）
func StopHostHistory() {
	hostHistoryState.mu.Lock()
	h := hostHistoryState.h
	hostHistoryState.h = nil
	hostHistoryState.mu.Unlock()
	if h == nil {
		return
	}
	close(h.stop)
	<-h.done
}

func (h *hostHistory) run() {
	defer close(h.done)
	t := time.NewTicker(hostHistoryInterval)
	defer t.Stop()
	// 启动即采一点（若立刻导出也有首点）
	h.sample(time.Now())
	for {
		select {
		case <-h.stop:
			return
		case now := <-t.C:
			h.sample(now)
		}
	}
}

func (h *hostHistory) sample(now time.Time) {
	pt, _ := sampleHostPoint(now)
	// 进程自观测（P-20261126-3 S2，三平台）：CPU% 差分（tracker 共享，host.json
	// process 段同源）+ RSS。darwin 的 ps %cpu 直接透传（tracker 在 darwin 无
	// 累计 CPU 秒原始口）——口径差异由 doc.Note 注明。
	sampleProcessFields(&pt)
	pt.Inflight = int(metrics.GaugeValue(inflightGaugeName))
	// 日志写区间统计（P-20261223-8 S1b）：窗 = 上一次采样 → 本次；LogWriteMaxMS
	// 由此从「启动以来的累计最大值」改为区间值（累计口径仍在
	// collection-report.logWrite.maxWaitMs/maxWriteMs），首点无区间=三字段缺席
	h.mu.Lock()
	since := h.lastFineAt
	h.lastFineAt = now
	h.mu.Unlock()
	if maxMS, p95MS, n := LogWriteIntervalStats(since); n > 0 {
		pt.LogWriteMaxMS = maxMS
		pt.LogWriteP95MS = p95MS
		pt.LogWriteSamples = int64(n)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pts) >= hostHistoryCapacity {
		copy(h.pts, h.pts[1:])
		h.pts[len(h.pts)-1] = pt
	} else {
		h.pts = append(h.pts, pt)
	}
	// 粗环聚合（P-20261223-8 S7）：攒满一个 60s 窗的细环点即聚合并入粗环。
	// 聚合在持锁内做（纯内存小计算，亚微秒级）；粗环溢出同细环覆盖式语义
	h.fineSinceCoarse = append(h.fineSinceCoarse, pt)
	if len(h.fineSinceCoarse) >= coarsePerLong {
		h.coarse = append(h.coarse, aggregateCoarsePoint(h.fineSinceCoarse))
		h.fineSinceCoarse = h.fineSinceCoarse[:0]
		if len(h.coarse) > hostHistoryLongCapacity {
			copy(h.coarse, h.coarse[1:])
			h.coarse = h.coarse[:hostHistoryLongCapacity]
		}
	}
}

// aggregateCoarsePoint 把一个 60s 窗的细环点聚合成粗环点：计量面（磁盘字节
// 增量、日志写样本数、cgroup 节流增量）求和，状态面（loadavg/PSI/在途/进程
// CPU/RSS/延迟/忙占比）取窗内最后一点，峰值面（日志写区间统计）取窗内最大，
// 吞吐面按 60s 窗重算。
func aggregateCoarsePoint(win []HostHistoryPoint) HostHistoryPoint {
	last := win[len(win)-1]
	out := last // 状态面基线=窗内最后一点
	// 计量面清零后求和（基线携带的是最后一点的值）
	out.DiskReadBytes, out.DiskWriteBytes = 0, 0
	out.LogWriteSamples = 0
	out.CgroupThrottledEventsDelta, out.CgroupThrottledUSecDelta = 0, 0
	for _, p := range win {
		out.DiskReadBytes += p.DiskReadBytes
		out.DiskWriteBytes += p.DiskWriteBytes
		out.LogWriteSamples += p.LogWriteSamples
		out.CgroupThrottledEventsDelta += p.CgroupThrottledEventsDelta
		out.CgroupThrottledUSecDelta += p.CgroupThrottledUSecDelta
		if p.LogWriteMaxMS > out.LogWriteMaxMS {
			out.LogWriteMaxMS = p.LogWriteMaxMS
		}
		if p.LogWriteP95MS > out.LogWriteP95MS {
			out.LogWriteP95MS = p.LogWriteP95MS
		}
	}
	// 吞吐按 60s 标称窗重算（细点 MBps 是 10s 口径的值，直接带过来口径错）
	out.DiskReadMBps = float64(out.DiskReadBytes) / (1024 * 1024) / hostHistoryLongInterval.Seconds()
	out.DiskWriteMBps = float64(out.DiskWriteBytes) / (1024 * 1024) / hostHistoryLongInterval.Seconds()
	// 延迟/忙占比保持「窗内最后一点」（它们本身是区间均值/占比，取最后一点
	// 是诚实的近似——加权合并需要各细点的 Δms/Δops 原始量，粗环不存）
	// 任一子点带 warmup 标记即继承（60s 窗跨越基线点时增量口径如实注记）
	for _, p := range win {
		if p.BaselineWarmup || p.ProcessCPUWarmup {
			out.BaselineWarmup = true
			out.ProcessCPUWarmup = true
			break
		}
	}
	return out
}

// HostHistorySnapshot 快照（未启动 status=skipped；三平台服务进程内均 ok，
// 平台差异走 skippedFields/Note）
func HostHistorySnapshot() HostHistory {
	doc := HostHistory{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Points:      []HostHistoryPoint{},
		Note: "10s sampling, 1h ring; values are guest-side only — host/hypervisor pauses still need host logs. " +
			"Deltas (disk sectors, processCpuPercent) are cumulative-counter differences over the sampling " +
			"interval; the first point is marked baselineWarmup/processCpuWarmup. processCpuPercent is " +
			"single-core normalized (can exceed 100%); on darwin it is ps's DECAYING AVERAGE (not an interval " +
			"delta) and on Windows the OS-level RSS/handles/thread view is in host.json process. " +
			"logWriteMaxMs/logWriteP95Ms/logWriteSamples are PER-INTERVAL values from the logwrite slow-sample " +
			"stream (only >=10ms flush batches are recorded — healthy <10ms writes are not in that distribution; " +
			"lifetime maxima live in collection-report.logWrite)",
	}
	hostHistoryState.mu.Lock()
	h := hostHistoryState.h
	hostHistoryState.mu.Unlock()
	if h == nil {
		doc.Status = "skipped"
		doc.Reason = "host history sampler is started by the service lifecycle only (offline CLI collection does not start it)"
		return doc
	}
	h.mu.Lock()
	doc.Points = append(doc.Points, h.pts...)
	h.mu.Unlock()
	doc.Status = "ok"
	doc.IntervalMS = hostHistoryInterval.Milliseconds()
	doc.Capacity = hostHistoryCapacity
	doc.Count = len(doc.Points)
	doc.SkippedFields = hostHistorySkippedFields()
	return doc
}

// renderHostHistoryJSON state/host-history.json
func renderHostHistoryJSON() string {
	buf, err := json.MarshalIndent(HostHistorySnapshot(), "", "  ")
	if err != nil {
		return "{}\n"
	}
	return string(buf) + "\n"
}

// HostHistoryLongSnapshot 粗粒度长环快照（P-20261223-8 S7）：1 分钟 × 1440 点
// （24h），由细环每 6 点聚合——同一采样器同一线程，无第二套 /proc 读取。
// 未启动 skipped（CLI 形态语义）
func HostHistoryLongSnapshot() HostHistory {
	doc := HostHistory{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Points:      []HostHistoryPoint{},
		Note: "1-minute coarse ring (24h), aggregated from 6 fine-ring points per point: metered fields " +
			"(disk byte deltas, log-write samples) are summed over the 60s window, gauges take the last " +
			"fine point, peak fields take the window max. Long view for cross-restart forensics — the " +
			"auto snapshot carries its compact form; values are guest-side only",
	}
	hostHistoryState.mu.Lock()
	h := hostHistoryState.h
	hostHistoryState.mu.Unlock()
	if h == nil {
		doc.Status = "skipped"
		doc.Reason = "host history sampler is started by the service lifecycle only"
		return doc
	}
	h.mu.Lock()
	doc.Points = append(doc.Points, h.coarse...)
	h.mu.Unlock()
	doc.Status = "ok"
	doc.IntervalMS = hostHistoryLongInterval.Milliseconds()
	doc.Capacity = hostHistoryLongCapacity
	doc.Count = len(doc.Points)
	doc.SkippedFields = hostHistorySkippedFields()
	return doc
}

// HostHistoryLongCompact 粗环紧凑序列化（自动快照嵌入用）：无缩进 + omitempty，
// 比整段 MarshalIndent 小三成以上且 agent 读取语义与 host-history.json 同形。
// 未启动返回 ok=false（快照段写 skipped 占位）
func HostHistoryLongCompact() (intervalMS int64, capacity, count int, points []byte, ok bool) {
	hostHistoryState.mu.Lock()
	h := hostHistoryState.h
	hostHistoryState.mu.Unlock()
	if h == nil {
		return 0, 0, 0, nil, false
	}
	h.mu.Lock()
	buf, err := json.Marshal(h.coarse)
	n := len(h.coarse)
	h.mu.Unlock()
	if err != nil {
		return 0, 0, 0, nil, false
	}
	return hostHistoryLongInterval.Milliseconds(), hostHistoryLongCapacity, n, buf, true
}
