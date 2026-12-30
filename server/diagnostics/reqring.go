package diagnostics

import (
	"encoding/json"
	"sync"
	"time"
)

// 进程内慢请求/异常请求环形（P-20261124-1 S1②）：state/requests.json 回答
// 「最近谁慢、谁 5xx、有没有 panic、那次请求的日志到底写没写出来」。
//
// 纪律：
//   - 只记 duration ≥1s 或 status ≥500 或 panic —— 全量计时会把环形挤成
//     基本无信息的 200 条健康请求（前端 30s 轮询 + 心跳就能塞满）；
//   - 绝不存 query/body/header；route 用 c.FullPath()（模板），unmatched 时
//     只写 "unmatched" 不写原始路径——未匹配路径可能含分享 token 等凭据段；
//   - panic 只留类型 + 截断摘要（200 字符），导出时再过 Redactor；
//   - 内存环 200 条，覆盖式写入（最旧先丢），单条结构定长无 unbounded 面。

// requestRingCapacity 慢请求环容量（覆盖式）
const requestRingCapacity = 200

// PanicSummaryMax panic 摘要字符上限（防止 panic 值携带超长内容）。
// 中间件（server/middleware/timeline.go）截断时引用本常量——两处各写 200
// 会在调整时漂移，而该值直接决定导出 JSON 的内存上界。
const PanicSummaryMax = 200

// RequestRecord 单条慢/异常请求（state/requests.json 条目）
type RequestRecord struct {
	// StartedAt 请求开始（本地时区 RFC3339 毫秒）
	StartedAt string `json:"startedAt"`
	// CompletedAt 请求完成（gin.Logger 写日志之后——见 middleware.RequestTimeline）
	CompletedAt string `json:"completedAt"`
	// DurationMS 端到端耗时。访问日志行经有界队列异步写（P-20261223-3），
	// 不在请求路径上——本耗时不含日志写；日志积压与队满丢弃看
	// collection-report.logWrite
	DurationMS int64 `json:"durationMs"`
	// FirstByteMS 请求开始到首次写出（响应头/首字节）的耗时（P-20261223-8 S4：
	// 包装 c.Writer 记首次写出时刻）。与 DurationMS 对读定位「慢在哪一段」：
	// FirstByte 缺席 + Duration 巨大 = handler 一个字节都没出（停顿的典型形态）；
	// FirstByte 小 + Duration 巨大 = 响应已开始但迟迟未结束（流式/写阻塞）。
	// 从未写出（纯状态码短路前异常等）缺席
	FirstByteMS int64 `json:"firstByteMs,omitempty"`
	// HandlerMS 处理链完成时刻−开始（c.Next 返回，Logger 之后的中间件位置——
	// 含访问日志**入队**，P-20261223-3 异步化后与 Duration 常态等差微秒级；
	// 价值在 panic 路径：HandlerMS 缺席=处理链没走完）
	HandlerMS int64 `json:"handlerMs,omitempty"`
	// Method HTTP 方法
	Method string `json:"method"`
	// Route 路由模板（c.FullPath；未匹配="unmatched"，绝不含实参）
	Route string `json:"route"`
	// Status 响应状态码（panic 记 500）
	Status int `json:"status"`
	// RID 请求关联 ID（与 X-Request-Id / 访问日志 rid= 对齐）
	RID string `json:"rid,omitempty"`
	// ClientIP 客户端 IP（排障必需；不含端口）
	ClientIP string `json:"clientIp,omitempty"`
	// WS WebSocket 升级请求（长连接时长不代表阻塞）
	WS bool `json:"ws,omitempty"`
	// Panic 处理链 panic（gin.Recovery 仍会写 500，这里留证据）
	Panic bool `json:"panic,omitempty"`
	// PanicSummary panic 值摘要（截断+脱敏；绝不含栈）
	PanicSummary string `json:"panicSummary,omitempty"`
	// Probe 探活类请求（/api/health 等；慢探活是服务卡死的第一信号）
	Probe bool `json:"probe,omitempty"`
	// Silent 请求期间没有任何日志写盘探针采样——正常访问日志行在 gin.Logger
	// 里写，panic 会跳过它；silent=true 即「这条请求在日志里查不到」
	Silent bool `json:"silent,omitempty"`
}

// slowRequestThreshold 慢请求阈值（与 proposals 的 1s 口径一致）
const slowRequestThreshold = time.Second

// recordSlowRequest 判定是否值得入环（duration/status/panic 任一命中）
func recordSlowRequest(rec RequestRecord) bool {
	return rec.Panic || rec.Status >= 500 || rec.DurationMS >= slowRequestThreshold.Milliseconds()
}

var requestRing = struct {
	mu  sync.Mutex
	buf []RequestRecord
	// dropped 覆盖式写入挤掉的条数（容器自身是定长，不需要额外上限）
	dropped int64
}{buf: make([]RequestRecord, 0, requestRingCapacity)}

// RecordRequest 记录一条请求（不在阈值内的直接丢弃，零分配）
func RecordRequest(rec RequestRecord) {
	if !recordSlowRequest(rec) {
		return
	}
	requestRing.mu.Lock()
	defer requestRing.mu.Unlock()
	if len(requestRing.buf) >= requestRingCapacity {
		// 覆盖最旧：定长环语义，O(n) 拷贝可接受（200 条 × 数十字节）
		copy(requestRing.buf, requestRing.buf[1:])
		requestRing.buf[len(requestRing.buf)-1] = rec
		requestRing.dropped++
		return
	}
	requestRing.buf = append(requestRing.buf, rec)
}

// RequestsSnapshot 环形快照（旧→新）
func RequestsSnapshot() []RequestRecord {
	requestRing.mu.Lock()
	defer requestRing.mu.Unlock()
	out := make([]RequestRecord, len(requestRing.buf))
	copy(out, requestRing.buf)
	return out
}

// requestTimeLayout RequestRecord 时间字段的格式（middleware.RequestTimeline 写入侧同款）
const requestTimeLayout = "2006-01-02T15:04:05.000Z07:00"

// requestsOverlapping 请求环内与 [winStart, winEnd] 时间窗重叠的条目（旧→新）。
// P-20261223-8 S2 停顿归因用：[startedAt, completedAt] 与窗口相交即计入。
// 解析失败的条目跳过（不猜）。
func requestsOverlapping(winStart, winEnd time.Time) []RequestRecord {
	recs := RequestsSnapshot()
	var out []RequestRecord
	for _, r := range recs {
		st, err1 := time.ParseInLocation(requestTimeLayout, r.StartedAt, time.Local)
		en, err2 := time.ParseInLocation(requestTimeLayout, r.CompletedAt, time.Local)
		if err1 != nil || err2 != nil {
			continue
		}
		// 相交判定：started ≤ winEnd 且 completed ≥ winStart
		if !st.After(winEnd) && !en.Before(winStart) {
			out = append(out, r)
		}
	}
	return out
}

// requestsDoc state/requests.json 顶层结构
type requestsDoc struct {
	GeneratedAt string          `json:"generatedAt"`
	Capacity    int             `json:"capacity"`
	Count       int             `json:"count"`
	Dropped     int64           `json:"dropped"`
	ThresholdMS int64           `json:"thresholdMs"`
	Requests    []RequestRecord `json:"requests"`
	Note        string          `json:"note"`
}

// requestsDocOf 文档构造（P-20261127-6 抽取自 renderRequestsJSON：自动快照
// 与整包渲染共用同一文档形状，零平行实现）（red 只动 panic 摘要：其余字段
// 全是我们自己填的模板/枚举/IP，没有自由文本）
func requestsDocOf(now time.Time, red *Redactor) requestsDoc {
	recs := RequestsSnapshot()
	requestRing.mu.Lock()
	dropped := requestRing.dropped
	requestRing.mu.Unlock()
	if red != nil {
		for i := range recs {
			recs[i].PanicSummary = red.Line(recs[i].PanicSummary)
		}
	}
	return requestsDoc{
		GeneratedAt: now.Format(time.RFC3339),
		Capacity:    requestRingCapacity,
		Count:       len(recs),
		Dropped:     dropped,
		ThresholdMS: slowRequestThreshold.Milliseconds(),
		Requests:    recs,
		Note: "only duration>=1s, status>=500 or panic are kept; no query/body/header is ever recorded. " +
			"duration does not include log writes — access-log lines go through a bounded queue written by a background goroutine " +
			"(queue backlog and dropped counts: collection-report.logWrite)",
	}
}

// renderRequestsJSON state/requests.json 渲染
func renderRequestsJSON(now time.Time, red *Redactor) string {
	buf, err := json.MarshalIndent(requestsDocOf(now, red), "", "  ")
	if err != nil {
		return "{}\n"
	}
	return string(buf) + "\n"
}

// ResetTimelineForTesting 清空进程内环（仅测试用：跨用例隔离）
func ResetTimelineForTesting() {
	requestRing.mu.Lock()
	requestRing.buf = requestRing.buf[:0]
	requestRing.dropped = 0
	requestRing.mu.Unlock()
	stopWatchdogForTesting()
	resetLogWriteForTesting()
	ResetRoutesForTesting()
}
