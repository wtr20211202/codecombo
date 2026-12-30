package diagnostics

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// 日志写盘探针（P-20261124-1 S1④ 立项；P-20261223-3 S2 随日志异步写对齐语义）：
// 日志行经有界队列由后台 goroutine 写出（server/app dailyHandler），访问日志行
// 不在请求路径上，请求时长不含日志写。探针两轴随之改为——waitMs = 日志行从
// 入队到开始写盘的排队时长（即「日志积压」，磁盘忙时这项先涨），writeMs =
// 按日文件缓冲的冲刷耗时；慢样本进内存环，导出进 collection-report.logWrite。
//
// 开销纪律：每行只付一次原子自增 + 一次 time.Now（入队时刻，供 wait 计算）；
// 锁内记账移到冲刷批次（每 200ms/64KB 一次），稳态开销比逐行记账低两个量级。

const (
	// logWriteRingCapacity 慢写样本环容量
	logWriteRingCapacity = 200
	// logWriteSlowThreshold 入环阈值（低于此值的写盘不可能是故障信号）
	logWriteSlowThreshold = 10 * time.Millisecond
)

// LogWriteSample 一条慢写样本
type LogWriteSample struct {
	At string `json:"at"`
	// AtUnixMS 采样时刻毫秒值（P-20261223-8 S1b：宿主时序环按区间过滤本流
	// ——RFC3339 字符串逐条解析贵，数值键便宜）
	AtUnixMS int64 `json:"atUnixMs,omitempty"`
	WaitMS   int64 `json:"waitMs"`
	WriteMS  int64 `json:"writeMs"`
}

var logWriteStats struct {
	mu         sync.Mutex
	seq        int64 // 已产出的日志行数（请求 silent 判定用；原子读；入队时自增）
	samples    int64 // 已记账的冲刷批次（含 Close 后同步直写，每行记一次）
	slow       []LogWriteSample
	maxWaitMS  int64
	maxWriteMS int64
	totalWait  int64
	totalWrite int64
	bridgeSeq  int64
	bridgeMax  int64
}

// LogWriteSequence 日志写入序列号（请求中间件对比起止值判断「这条请求有没有
// 产出日志行」）。语义锚在入队时刻（P-20261223-3）：行一旦产出即成立，与
// 后台实际落盘解耦——队列积压/冲刷延迟不改变 silent 判定
func LogWriteSequence() int64 { return atomic.LoadInt64(&logWriteStats.seq) }

// MarkLogEnqueue 日志行产出时自增序列号。生产者调用（dailyHandler.Handle 的
// 入队/直写路径）；消费者不再计数——探针记账随异步化移到冲刷批次
func MarkLogEnqueue() { atomic.AddInt64(&logWriteStats.seq, 1) }

// RecordLogWrite 记一个记账单元：消费者冲刷批次口径（wait = 批内最早入队行
// 到冲刷开始的排队时长 = 本批「日志积压」峰值，write = 文件缓冲冲刷耗时）；
// Close 后同步直写路径按行记（wait 传 0）
func RecordLogWrite(wait, write time.Duration) {
	logWriteStats.mu.Lock()
	logWriteStats.samples++
	logWriteStats.totalWait += wait.Milliseconds()
	logWriteStats.totalWrite += write.Milliseconds()
	if w := wait.Milliseconds(); w > logWriteStats.maxWaitMS {
		logWriteStats.maxWaitMS = w
	}
	if w := write.Milliseconds(); w > logWriteStats.maxWriteMS {
		logWriteStats.maxWriteMS = w
	}
	if wait+write >= logWriteSlowThreshold {
		now := time.Now()
		s := LogWriteSample{At: now.Format(time.RFC3339Nano), AtUnixMS: now.UnixMilli(), WaitMS: wait.Milliseconds(), WriteMS: write.Milliseconds()}
		if len(logWriteStats.slow) >= logWriteRingCapacity {
			copy(logWriteStats.slow, logWriteStats.slow[1:])
			logWriteStats.slow[len(logWriteStats.slow)-1] = s
		} else {
			logWriteStats.slow = append(logWriteStats.slow, s)
		}
	}
	logWriteStats.mu.Unlock()
}

// RecordLogBridge 记一次 slogWriter 桥接总耗时（脱敏 + slog 链 + 非阻塞入队）。
// 异步化后不再含磁盘写（P-20261223-3），异常飙高只剩 slog 自身开销一类解释。
func RecordLogBridge(d time.Duration) {
	atomic.AddInt64(&logWriteStats.bridgeSeq, 1)
	ms := d.Milliseconds()
	logWriteStats.mu.Lock()
	if ms > logWriteStats.bridgeMax {
		logWriteStats.bridgeMax = ms
	}
	logWriteStats.mu.Unlock()
}

// LogWriteIntervalStats 本采样区间 [since, now) 的日志写耗时统计（P-20261223-8
// S1b）：宿主时序环每点的区间 max/p95 数据源就是本口。口径如实：慢样本流只收
// ≥10ms 的冲刷批次记账（P-20261223-3 的语义对齐——waitMs=队列积压、writeMs=
// 缓冲冲刷），健康流量（<10ms）不在分布里，p95 是「慢尾的 p95」不是全量 p95。
// since 零值 = 无区间语义（首个采样点无前值），返回 0,0,0
func LogWriteIntervalStats(since time.Time) (maxMS, p95MS int64, samples int) {
	if since.IsZero() {
		return 0, 0, 0
	}
	logWriteStats.mu.Lock()
	defer logWriteStats.mu.Unlock()
	cut := since.UnixMilli()
	vals := make([]int64, 0, 64)
	for _, s := range logWriteStats.slow {
		if s.AtUnixMS >= cut {
			vals = append(vals, s.WaitMS+s.WriteMS)
		}
	}
	if len(vals) == 0 {
		return 0, 0, 0
	}
	sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
	maxMS = vals[len(vals)-1]
	// 最近秩口径：ceil(0.95*n)-1（n=3 → 第 3 名；n=20 → 第 19 名）
	p95MS = vals[percentileIndex(len(vals), 0.95)]
	return maxMS, p95MS, len(vals)
}

// 日志异步写队列遥测（P-20261223-3）：丢行计数由生产者在队满丢弃时累加，
// 队列容量由消费者启动时登记。进程全局单份——服务进程只有一个 dailyHandler
// 实例；测试串行构造多实例时共用一份，容量口径为「最后一次登记」。
//
// dropped 与 stderrDropped 分账是刻意的：主队列丢行=日志行真的丢了（文件与
// 控制台都没有）；stderr 小队列丢行只是控制台回显没跟上——行仍在按日文件里，
// 文件才是 servicelogs/诊断包读取的记录面。若同计入 dropped，消费积压回放
// （消费速度≫stderr 逐行 write 系统调用）会让 dropped 常态虚高，与提案风险
// 说明①「丢行只在 8192 行主队列积压时发生」矛盾，overflow 汇总行也会误报。
var logQueueTelemetry struct {
	dropped       atomic.Int64 // 主队列丢行（真丢失：文件里没有这行）
	stderrDropped atomic.Int64 // stderr 回显队丢行（文件里有，仅控制台没回显）
	capacity      atomic.Int64
}

// MarkLogDropped 主队列丢 n 行（真丢失；消费者据此补写 overflow 汇总行）
func MarkLogDropped(n int64) { logQueueTelemetry.dropped.Add(n) }

// LogDroppedTotal 主队列累计丢弃行数
func LogDroppedTotal() int64 { return logQueueTelemetry.dropped.Load() }

// MarkLogStderrDropped stderr 回显队丢 n 行（控制台没回显，文件里仍在）
func MarkLogStderrDropped(n int64) { logQueueTelemetry.stderrDropped.Add(n) }

// SetLogQueueCapacity 消费者启动时登记异步写队列容量（0=未启用异步队列）
func SetLogQueueCapacity(capacity int) { logQueueTelemetry.capacity.Store(int64(capacity)) }

// LogWriteStats logWrite 段（collection-report 用）
type LogWriteStats struct {
	Samples       int64            `json:"samples"`
	BridgeCall    int64            `json:"bridgeCalls"`
	MaxWaitMS     int64            `json:"maxWaitMs"`
	MaxWriteMS    int64            `json:"maxWriteMs"`
	AvgWaitMS     int64            `json:"avgWaitMs"`
	AvgWriteMS    int64            `json:"avgWriteMs"`
	MaxBridgeMS   int64            `json:"maxBridgeMs"`
	Dropped       int64            `json:"dropped"`                 // 主队列丢行累计（真丢失：文件里没有这行）
	StderrDropped int64            `json:"stderrDropped,omitempty"` // stderr 回显队丢行（文件里仍在，仅控制台没回显）
	QueueCap      int64            `json:"queueCap"`                // 异步写主队列容量（0=未启用）
	RingFull      bool             `json:"ringFull,omitempty"`
	Slow          []LogWriteSample `json:"slowSamples,omitempty"`
	Note          string           `json:"note"`
}

// LogWriteSnapshot 取日志写盘探针快照
func LogWriteSnapshot() LogWriteStats {
	logWriteStats.mu.Lock()
	defer logWriteStats.mu.Unlock()
	snap := LogWriteStats{
		Samples:       logWriteStats.samples,
		BridgeCall:    logWriteStats.bridgeSeq,
		MaxWaitMS:     logWriteStats.maxWaitMS,
		MaxWriteMS:    logWriteStats.maxWriteMS,
		MaxBridgeMS:   logWriteStats.bridgeMax,
		Dropped:       logQueueTelemetry.dropped.Load(),
		StderrDropped: logQueueTelemetry.stderrDropped.Load(),
		QueueCap:      logQueueTelemetry.capacity.Load(),
		RingFull:      len(logWriteStats.slow) >= logWriteRingCapacity,
		Note: "log lines are handed to a bounded queue and written by a background writer; " +
			"request durations do NOT include log writes. waitMs = queue backlog (enqueue to " +
			"write start), writeMs = daily-file buffer flush, recorded per flush batch. " +
			"Only samples >=10ms are kept. dropped = lines lost when the main queue was full " +
			"(a WARN summary line is appended once the queue settles); stderrDropped = console " +
			"echo backlog only, those lines are still in the daily file.",
	}
	if logWriteStats.samples > 0 {
		snap.AvgWaitMS = logWriteStats.totalWait / logWriteStats.samples
		snap.AvgWriteMS = logWriteStats.totalWrite / logWriteStats.samples
	}
	snap.Slow = append(snap.Slow, logWriteStats.slow...)
	return snap
}

func resetLogWriteForTesting() {
	logWriteStats.mu.Lock()
	atomic.StoreInt64(&logWriteStats.seq, 0)
	atomic.StoreInt64(&logWriteStats.bridgeSeq, 0)
	logWriteStats.samples = 0
	logWriteStats.slow = nil
	logWriteStats.maxWaitMS = 0
	logWriteStats.maxWriteMS = 0
	logWriteStats.totalWait = 0
	logWriteStats.totalWrite = 0
	logWriteStats.bridgeMax = 0
	logQueueTelemetry.dropped.Store(0)
	logQueueTelemetry.stderrDropped.Store(0)
	logQueueTelemetry.capacity.Store(0)
	logWriteStats.mu.Unlock()
}
