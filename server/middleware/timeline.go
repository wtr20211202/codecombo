package middleware

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"codecombo/server/diagnostics"

	"github.com/gin-gonic/gin"
)

// 请求时间线记录中间件（P-20261124-1 S1①②）。
//
// 挂载位置（app.go）——必须在 gin.Recovery 之内、gin.Logger 之外：
//
//	Recovery → RequestTimeline → Logger → RequestID → …路由
//
// 为什么不是「Metrics 那样全量计时」：请求环只收慢/异常样本（见
// diagnostics.RecordRequest 的阈值），稳态零分配；in-flight 复用 Metrics 的
// 既有 gauge，不新造计数面。
//
// 为什么在 Logger 之外、Recovery 之内：
//   - 在 Logger 之外：gin.Logger 在 c.Next() 返回后才写访问日志行，只有外层
//     defer 能看到这次写盘是否真的发生（silent 判定）；也是接收 Logger 之后
//     状态码的唯一位置。
//   - 在 Recovery 之内：defer 先于 Recovery 的 recover 执行，能拿到 panic 值
//     （panic 后 Logger 不会写行，silent=true 正是「日志里查不到这条请求」）；
//     记录后原样 re-panic，500 响应仍由 Recovery 统一写出，行为不变。
//
// panic 摘要只留类型 + 截断文本（≤200 字符），不带栈；导出时再过 Redactor。

// firstByteRecorder 包装 gin.ResponseWriter 记首次写出时刻（P-20261223-8 S4）：
// 覆盖响应面的四个写出入口（Write/WriteString/WriteHeader/WriteHeaderNow），
// 其余方法经嵌入透传——首字节前的耗时（handler 计算段）与首字节后的耗时
// （响应体传输段）由此可分
type firstByteRecorder struct {
	gin.ResponseWriter
	firstWriteAt time.Time
}

func (w *firstByteRecorder) mark() {
	if w.firstWriteAt.IsZero() {
		w.firstWriteAt = time.Now()
	}
}

func (w *firstByteRecorder) Write(b []byte) (int, error) {
	w.mark()
	return w.ResponseWriter.Write(b)
}

func (w *firstByteRecorder) WriteString(s string) (int, error) {
	w.mark()
	return w.ResponseWriter.WriteString(s)
}

func (w *firstByteRecorder) WriteHeader(code int) {
	w.mark()
	w.ResponseWriter.WriteHeader(code)
}

func (w *firstByteRecorder) WriteHeaderNow() {
	w.mark()
	w.ResponseWriter.WriteHeaderNow()
}

// RequestTimeline 请求时间线记录
func RequestTimeline() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		logSeq := diagnostics.LogWriteSequence()
		// 请求分段（P-20261223-8 S4）：writer 换成首字节记录形态——下游
		// （Logger 与路由）照常用 c.Writer 写响应，首字节时刻被动捕获；
		// ResponseWriter 接口全实现（嵌入透传）， Hijack/Flush 等不受影响
		fw := &firstByteRecorder{ResponseWriter: c.Writer}
		c.Writer = fw
		handlerDone := time.Time{}
		defer func() {
			p := recover()
			end := time.Now()
			status := c.Writer.Status()
			if p != nil {
				status = http.StatusInternalServerError
			}
			route := c.FullPath()
			if route == "" {
				// 未匹配路由绝不写原始路径：分享短链/回调 token 就在路径段里
				route = "unmatched"
			}
			rec := diagnostics.RequestRecord{
				StartedAt:   start.Format("2006-01-02T15:04:05.000Z07:00"),
				CompletedAt: end.Format("2006-01-02T15:04:05.000Z07:00"),
				DurationMS:  end.Sub(start).Milliseconds(),
				Method:      c.Request.Method,
				Route:       route,
				Status:      status,
				RID:         RequestIDFromGin(c),
				ClientIP:    c.ClientIP(),
				WS:          strings.EqualFold(c.GetHeader("Upgrade"), "websocket"),
				Probe:       isProbeRoute(route),
				Silent:      diagnostics.LogWriteSequence() == logSeq,
			}
			// 请求分段（P-20261223-8 S4）：HandlerMS 在 body 里 c.Next() 返回后
			// 采到（panic 通路跳过它——缺席即「处理链没走完」的证据）；
			// FirstByteMS 是 writer 包装被动捕获的首字节时刻
			if !handlerDone.IsZero() {
				rec.HandlerMS = handlerDone.Sub(start).Milliseconds()
			}
			if !fw.firstWriteAt.IsZero() {
				rec.FirstByteMS = fw.firstWriteAt.Sub(start).Milliseconds()
			}
			if p != nil {
				rec.Panic = true
				rec.PanicSummary = panicSummary(p)
			}
			diagnostics.RecordRequest(rec)
			// 路由级热点聚合（P-20261126-3 S4）：复用上面同一次耗时读取，不新造
			// 计时中间件（P-20261124-1 S1① 中间件顺序不动）；WS 只计次不计时长
			diagnostics.RecordRouteSample(route, c.Request.URL.Path, int64(status), rec.DurationMS, rec.WS)
			if p != nil {
				panic(p) // Recovery 照旧写 500 并收尾
			}
		}()
		c.Next()
		handlerDone = time.Now()
	}
}

// isProbeRoute 探活/指标类路由：慢探活是「服务卡死」的第一信号，单列标记
func isProbeRoute(route string) bool {
	switch route {
	case "/api/health", "/api/healthz", "/api/metrics", "/api/system/health":
		return true
	}
	return false
}

// panicSummary panic 值摘要：类型名 + 截断文本（不含栈）
func panicSummary(p any) string {
	var s string
	switch v := p.(type) {
	case error:
		s = fmt.Sprintf("%T: %v", p, v)
	case string:
		s = "string: " + v
	default:
		s = fmt.Sprintf("%T: %v", p, v)
	}
	if len(s) > diagnostics.PanicSummaryMax {
		s = s[:diagnostics.PanicSummaryMax] + "…"
	}
	return s
}
