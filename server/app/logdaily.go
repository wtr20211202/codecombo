// 服务日志子系统：dailyHandler（slog → 异步有界队列 → 按日文件 + stderr）
// 与 gin 访问日志桥接。P-20261223-3 异步化时从 app.go 拆出（体量守卫，
// 2026-11-18 决议 33）——本文件自持日志写全链，app.go 只做装配（构造
// handler、slog.SetDefault、gin.DefaultWriter 指向 slogWriter）。
package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"codecombo/server/diagnostics"
	"codecombo/server/middleware"
	"codecombo/server/share"

	"github.com/gin-gonic/gin"
)

// ==================== 日志 ====================

// 日志异步写参数（P-20261223-3：日志行经有界队列由后台写出，响应不再等日志
// 落盘——此前每行一次无缓冲 write 系统调用且在请求路径上，虚拟机磁盘一忙
// 单行日志能写 10 秒、28 个请求因一行访问日志集体晚 1.2 秒返回）
const (
	// logQueueCapacity 主队列容量（行）：积压到这个量级才丢行，正常流量下
	// 远大于 200ms 冲刷窗口的产出
	logQueueCapacity = 8192
	// stderrQueueCapacity stderr 独立小队列容量（行）：Windows 控制台被鼠标
	// 选中冻结时卡住的只有 stderr 这一路，日志文件不跟着停
	stderrQueueCapacity = 256
	// logFlushInterval 文件缓冲冲刷周期：日志 tail 与诊断包读文件最多晚这个
	// 值看到新行（已声明的取舍）
	logFlushInterval = 200 * time.Millisecond
	// logFileFlushBytes 文件缓冲大小：写系统调用从「每行一次」降到
	// 「每 64KB 或 200ms 一次」，约三个量级
	logFileFlushBytes = 64 * 1024
	// logCloseDrainTimeout Close/Flush 排空在途行的截止时间：优雅停机把队列
	// 写完再关文件；磁盘彻底卡死时按截止放弃（强退丢在途行是已声明取舍）
	logCloseDrainTimeout = 2 * time.Second
)

// logLine 主队列条目：at 是入队时刻，消费者以此计算探针 waitMs（日志积压）
type logLine struct {
	text string
	at   time.Time
}

// dailyHandler 实现 slog.Handler：日志行非阻塞入队，文件与 stderr 由后台
// goroutine 按序写出（stderr 走独立小队列）。文件写出只发生在消费者
// goroutine（外加 Close 之后的同步直写路径），按日轮转因此不再需要逐行互斥锁。
// 队满即丢行并计数（诊断包 dropped + 队列回落补写汇总行），绝不阻塞请求 goroutine
type dailyHandler struct {
	// mu 只护 curDate/curFile：消费者轮转/退出与 Close 后直写路径的交接点
	//（消费者逐行写走自己的本地 bufio，不经此锁）
	mu      sync.Mutex
	logDir  string
	prefix  string
	curDate string
	curFile *os.File
	maxAge  int
	// maxAgeFn 留存天数动态读取口（P-20261003-123）：settings 就绪后由组合根
	// 注入一次、此后只读（写入发生在任何巡更 goroutine 启动之前，无数据竞争）。
	// 每次清理执行时取最新配置，调整 settings.logRetentionDays 次日巡更生效
	// 无需重启；未注入（启动初期 settings 未就绪的首轮兜底清理）回落 maxAge
	maxAgeFn func() int
	// level 指针形态（P-20261122-9 必改C）：CC_LOG_LEVEL 解析结果挂 LevelVar，
	// Enabled 每记录读一次 Level()——切换级别无需重建 handler/重启之外的机制，
	// 也给「诊断模式短窗开启」留下运行期调整口（当前入口仅 env，评审拒绝设置页）
	level *slog.LevelVar

	// ---- 异步写（P-20261223-3）----
	// startOnce 随首次 Handle 惰性创建队列通道与消费 goroutine：通道字段此前
	// 必须保持 nil（零值 handler 照常可用；nil 通道发送会永久阻塞，不允许
	// 「先声明后 make」的两段式）。Close 已先行时 start 不再起消费者
	startOnce sync.Once
	// queue 主队列（有界；队满非阻塞丢弃并计数）
	queue chan logLine
	// stderrQueue stderr 独立小队列：stderr 慢不回压文件写
	stderrQueue chan string
	// flushReq 冲刷握手（容量 1）：Flush 等消费者把在途行全部落盘再返回
	flushReq chan chan struct{}
	// done/stderrStop 关闭信号；consumerDone/stderrDone 消费者退出回执
	done         chan struct{}
	stderrStop   chan struct{}
	consumerDone chan struct{}
	stderrDone   chan struct{}
	// closed 置位后 Handle 一律同步直写（Close 之后的尾到达日志不进队列）
	closed atomic.Bool
	// closeOnce Close 幂等（defer 与 os.Exit 前的显式 Flush/Close 并存）
	closeOnce sync.Once
	// queueCap 队列容量（0=缺省 logQueueCapacity；测试注入小容量用）
	queueCap int
}

// legacyLogPrefix 旧版日志文件名前缀（P-20261025-1 标识切换前的存量文件）。
// CleanOldLogs 对新旧两个前缀同规则清理；读取侧兜底见 api/system/servicelogs.go
// 的 legacyLogPrefix（app↔api 单向依赖不可反向 import，双处字面量同名同步）
const legacyLogPrefix = "simple-coding"

// effectiveMaxAge 当前生效留存天数：优先动态读取口（越界脏值已由
// OrDefault 读取侧收敛默认），未注入回落构造默认
func (h *dailyHandler) effectiveMaxAge() int {
	if h.maxAgeFn != nil {
		return h.maxAgeFn()
	}
	return h.maxAge
}

// Enabled 级别过滤：读 LevelVar（必改C），nil 兜底 Info——零值 handler 的
// 测试构造不因新增指针字段而 panic
func (h *dailyHandler) Enabled(_ context.Context, l slog.Level) bool {
	if h.level == nil {
		return l >= slog.LevelInfo
	}
	return l >= h.level.Level()
}

func (h *dailyHandler) Handle(_ context.Context, r slog.Record) error {
	// 格式化与旧同步实现逐字节一致——本行格式是 servicelogs 查看器/诊断包
	// loganalysis 的解析契约，不变
	buf := make([]byte, 0, 256)
	buf = append(buf, r.Time.Format("2006-01-02 15:04:05")...)
	buf = append(buf, " ["...)
	buf = append(buf, r.Level.String()...)
	buf = append(buf, "] "...)
	buf = append(buf, r.Message...)
	r.Attrs(func(a slog.Attr) bool {
		buf = append(buf, ' ')
		buf = append(buf, a.Key...)
		buf = append(buf, '=')
		buf = append(buf, a.Value.String()...)
		return true
	})
	line := string(buf)

	// 序列号在产出时刻自增（请求 Silent 判定的语义锚点，P-20261223-3 S2：
	// 行一旦产出即成立，不随后台落盘延迟漂移）
	diagnostics.MarkLogEnqueue()

	if h.closed.Load() {
		// Close 之后再到：同步直写（消费者已退出/退出中，不进队列）
		t0 := time.Now()
		h.writeDirect(line)
		diagnostics.RecordLogWrite(0, time.Since(t0))
		return nil
	}
	h.startOnce.Do(h.start)
	entry := logLine{text: line, at: time.Now()}
	if h.queue == nil {
		// start 与 Close 的竞态落败（Close 先置 closed）：走直写
		t0 := time.Now()
		h.writeDirect(entry.text)
		diagnostics.RecordLogWrite(0, time.Since(t0))
		return nil
	}
	h.tryEnqueue(entry)
	return nil
}

// tryEnqueue 非阻塞入队：队满即丢并计数，绝不阻塞请求 goroutine（日志积压由
// 探针 waitMs 呈现，磁盘再忙也不拖响应——本提案的立项动机）。队列由 start
// 惰性创建；测试可手工装配小容量队列直调本方法确定性验证丢弃路径
func (h *dailyHandler) tryEnqueue(e logLine) {
	select {
	case h.queue <- e:
	default:
		diagnostics.MarkLogDropped(1)
	}
}

// start 惰性装配队列通道与两个消费者 goroutine（仅经 startOnce 进入）。
// Close 已先行时不再起消费者（防「Close 后 Flush 补装配」路径泄漏 goroutine）
func (h *dailyHandler) start() {
	if h.closed.Load() {
		return
	}
	qcap := h.queueCap
	if qcap <= 0 {
		qcap = logQueueCapacity
	}
	h.queue = make(chan logLine, qcap)
	h.stderrQueue = make(chan string, stderrQueueCapacity)
	h.flushReq = make(chan chan struct{}, 1)
	h.done = make(chan struct{})
	h.stderrStop = make(chan struct{})
	h.consumerDone = make(chan struct{})
	h.stderrDone = make(chan struct{})
	diagnostics.SetLogQueueCapacity(qcap)
	go h.consumeLoop()
	go h.stderrLoop()
}

// consumeLoop 单一文件写者：按日轮转、bufio 缓冲、周期冲刷、冲刷握手与停机
// 排空都在本 goroutine 串行完成
func (h *dailyHandler) consumeLoop() {
	defer close(h.consumerDone)
	ticker := time.NewTicker(logFlushInterval)
	defer ticker.Stop()
	st := &logConsumer{}
	for {
		select {
		case <-h.done:
			// 停机排空：截止时间内把在途行写完，最后冲刷 + 关文件
			st.drainDeadline(h, logCloseDrainTimeout)
			return
		case ack := <-h.flushReq:
			st.drainAll(h)
			st.flush()
			close(ack)
		case e := <-h.queue:
			st.write(h, e)
			st.reportOverflowIfSettled(h)
		case <-ticker.C:
			st.flush()
		}
	}
}

// logConsumer 消费者私有状态：缓冲写、本冲刷批次最早入队时刻（探针 wait 口径）
// 与已补写汇总的丢弃数。只在消费者 goroutine 内被触碰（测试同 goroutine 直调）
type logConsumer struct {
	bw            *bufio.Writer
	oldest        time.Time
	reportedDrops int64
}

func (s *logConsumer) write(h *dailyHandler, e logLine) {
	if s.oldest.IsZero() {
		s.oldest = e.at
	}
	s.bw = h.consumerWriteLine(s.bw, e.text)
}

// drainAll 排空当前队列快照（冲刷握手用：无截止，队列只在生产者并发追加）
func (s *logConsumer) drainAll(h *dailyHandler) {
	for {
		select {
		case e := <-h.queue:
			s.write(h, e)
		default:
			return
		}
	}
}

// drainDeadline 停机排空：截止时间内清干队列；到点未清干（磁盘卡死类）把
// 余量计入丢弃留痕后收尾，保退出时限
func (s *logConsumer) drainDeadline(h *dailyHandler, d time.Duration) {
	deadline := time.Now().Add(d)
	for {
		select {
		case e := <-h.queue:
			s.write(h, e)
		default:
			s.flush()
			h.closeFile()
			return
		}
		if time.Now().After(deadline) {
			diagnostics.MarkLogDropped(int64(len(h.queue)))
			s.flush()
			h.closeFile()
			return
		}
	}
}

// flush 冲刷文件缓冲并记账探针：wait = 本批最早入队行到冲刷开始的排队时长
// （「日志积压」），write = 冲刷耗时。空批次不记账
func (s *logConsumer) flush() {
	if s.bw == nil {
		return
	}
	t0 := time.Now()
	err := s.bw.Flush()
	flushed := time.Since(t0)
	if !s.oldest.IsZero() {
		diagnostics.RecordLogWrite(t0.Sub(s.oldest), flushed)
		s.oldest = time.Time{}
	}
	if err != nil {
		// 冲刷失败每批次只留一行（磁盘满/被拔时的可见性，不逐行刷屏）
		fmt.Fprintf(os.Stderr, "log flush failed: %v\n", err)
	}
}

// reportOverflowIfSettled 丢弃汇总（P-20261223-3）：发生过丢弃且队列回落到
// 半满时补写一行 WARN——队列仍满说明生产持续过载，汇总行自己也会被挤掉，
// 等回落在写。丢弃计数是进程全局账（diagnostics），汇总差值口径在消费者内自洽
func (s *logConsumer) reportOverflowIfSettled(h *dailyHandler) {
	total := diagnostics.LogDroppedTotal()
	if total <= s.reportedDrops || len(h.queue)*2 > cap(h.queue) {
		return
	}
	s.reportedDrops = total
	line := fmt.Sprintf("%s [WARN] log queue overflow: dropped %d lines",
		time.Now().Format("2006-01-02 15:04:05"), total)
	s.write(h, logLine{text: line, at: time.Now()})
}

// stderrLoop stderr 独立消费者：主消费者把行投进 stderrQueue 后即刻写下一行
// 文件，本 goroutine 慢/卡（Windows 控制台被选中冻结）不回压文件写
func (h *dailyHandler) stderrLoop() {
	defer close(h.stderrDone)
	for {
		select {
		case <-h.stderrStop:
			for {
				select {
				case line := <-h.stderrQueue:
					fmt.Fprintln(os.Stderr, line)
				default:
					return
				}
			}
		case line := <-h.stderrQueue:
			fmt.Fprintln(os.Stderr, line)
		}
	}
}

// consumerWriteLine 消费者侧单行写出：按日轮转（文件先行）+ 缓冲写，再投
// stderr 小队列。返回更新后的缓冲写（轮转会换底层文件）
func (h *dailyHandler) consumerWriteLine(bw *bufio.Writer, line string) *bufio.Writer {
	today := time.Now().Format("2006-01-02")
	if bw == nil || h.curDate != today {
		if bw != nil {
			bw.Flush() // 旧日文件收尾冲刷
		}
		h.closeFile()
		logPath := filepath.Join(h.logDir, h.prefix+"-"+today+".log")
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			// 与旧同步实现同口径：文件打不开则只走 stderr，下一行重试轮转
			fmt.Fprintf(os.Stderr, "failed to open log file: %v\n", err)
			if bw != nil {
				bw.Reset(io.Discard) // 底层文件已关，缓冲改投弃防悬空写
			}
		} else {
			h.mu.Lock()
			h.curDate = today
			h.curFile = f
			h.mu.Unlock()
			if bw == nil {
				bw = bufio.NewWriterSize(f, logFileFlushBytes)
			} else {
				bw.Reset(f)
			}
		}
	}
	if bw != nil {
		// bufio 首错粘滞：写入失败会由本批次 flush 统一回报（flush 的
		// 「log flush failed」单点留痕），此处逐行记账会在磁盘满时刷屏——
		// 显式弃置（.golangci.yml 豁免纪律②；errcheck preset 不含 bufio）
		_, _ = bw.WriteString(line)
		_ = bw.WriteByte('\n')
	}
	// stderr 独立小队列投递：队满即丢（stderr 冻结/回显积压不停文件写）。
	// 单独计入 stderrDropped 而非 dropped——行仍在文件里，不算真丢失；若并入
	// dropped，积压回放（消费速度≫stderr 逐行写）会让丢行账常态虚高
	select {
	case h.stderrQueue <- line:
	default:
		diagnostics.MarkLogStderrDropped(1)
	}
	return bw
}

// closeFile 关闭并清空当前文件句柄。mu 是它与 Close 后直写路径的交接点
// （消费者退出前的终态由此对直写路径可见）
func (h *dailyHandler) closeFile() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.curFile != nil {
		h.curFile.Close()
		h.curFile = nil
	}
}

// writeDirect Close 之后的同步直写：不经队列（消费者已退出/退出中），文件
// 追加 + stderr 各一次。只发生在停机尾窗，性能不敏感。与仍在排空的消费者
// 并发时可能对同一文件各持一份句柄——O_APPEND 追加交错无害，行仍有 stderr 兜底
func (h *dailyHandler) writeDirect(line string) {
	h.mu.Lock()
	f := h.curFile
	today := time.Now().Format("2006-01-02")
	if f == nil || h.curDate != today {
		if f != nil {
			f.Close()
			f = nil
		}
		logPath := filepath.Join(h.logDir, h.prefix+"-"+today+".log")
		nf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to open log file: %v\n", err)
		} else {
			h.curDate = today
			h.curFile = nf
			f = nf
		}
	}
	if f != nil {
		fmt.Fprintln(f, line)
	}
	h.mu.Unlock()
	fmt.Fprintln(os.Stderr, line)
}

// Flush 把在途日志行全部落盘后返回（消费者冲刷握手，截止 logCloseDrainTimeout
// 防磁盘卡死拖住强退路径）。两处绕过 defer 的 os.Exit（二次信号强退/npm
// wrapper 重启）之前必须调用——os.Exit 不跑 defer，P-20261223-3
func (h *dailyHandler) Flush() {
	h.startOnce.Do(h.start)
	if h.queue == nil {
		return // 队列未启用（未写过日志/Close 先行）：没有缓冲在途
	}
	ack := make(chan struct{})
	select {
	case h.flushReq <- ack:
	case <-h.consumerDone:
		return // 消费者已退出：排空由 Close 负责
	default:
		return // 已有冲刷在途：它按 FIFO 顺带排空本方行
	}
	select {
	case <-ack:
	case <-h.consumerDone:
	case <-time.After(logCloseDrainTimeout):
	}
}

// WithAttrs 返回自身；当前不支持 slog.With() 预附加属性
func (h *dailyHandler) WithAttrs(attrs []slog.Attr) slog.Handler { return h }
func (h *dailyHandler) WithGroup(name string) slog.Handler       { return h }

// Close 幂等（sync.Once）：置 closed 后通知消费者在 logCloseDrainTimeout 内
// 排空在途行并关文件；之后的日志一律同步直写不丢。本仓唯一绕过 defer 的
// os.Exit（app.go 二次信号/npm wrapper）已在此前显式 Flush
func (h *dailyHandler) Close() {
	h.closeOnce.Do(func() {
		h.closed.Store(true)
		if h.queue == nil {
			return // 队列从未启用（零值/未写过日志）：无可排空
		}
		// done/stderrStop 与 queue 在 start() 一并创建，这里仍逐个判 nil：
		// 测试可只手工装配 queue 直调 tryEnqueue（消费通道不存在，无可通知）
		if h.done != nil {
			close(h.done)
		}
		if h.stderrStop != nil {
			close(h.stderrStop)
		}
		// 排空自带截止，回执等待再加 1s 余量封顶（两个回执共享同一截止——
		// 消费者被磁盘彻底卡死时进程退出不被拖死；回执通道缺失（测试手工
		// 装配队列）时 nil 通道永不就绪，靠截止放行）
		deadline := time.Now().Add(logCloseDrainTimeout + time.Second)
		waitExited := func(ch chan struct{}) {
			select {
			case <-ch:
			case <-time.After(time.Until(deadline)):
			}
		}
		waitExited(h.consumerDone)
		waitExited(h.stderrDone)
	})
}

func (h *dailyHandler) CleanOldLogs() {
	entries, err := os.ReadDir(h.logDir)
	if err != nil {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -h.effectiveMaxAge())
	// 双前缀清理：新前缀照旧，旧前缀（标识切换前存量）同规则滚出保留期——
	// 否则旧文件永生（读侧已不产新文件，旧前缀只减不增）
	prefixes := []string{h.prefix + "-", legacyLogPrefix + "-"}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		matched := ""
		for _, p := range prefixes {
			if strings.HasPrefix(entry.Name(), p) && strings.HasSuffix(entry.Name(), ".log") {
				matched = p
				break
			}
		}
		if matched == "" {
			continue
		}
		dateStr := strings.TrimSuffix(strings.TrimPrefix(entry.Name(), matched), ".log")
		t, err := time.Parse("2006-01-02", dateStr)
		if err != nil {
			continue
		}
		if t.Before(cutoff) {
			os.Remove(filepath.Join(h.logDir, entry.Name()))
		}
	}
}

// ginLogFormatter gin 访问日志 formatter：gin 默认行尾追加 rid=<request-id>
// （P-20261003-216）。行仍经 slogWriter 桥接（RedactLogLine 脱敏照旧生效），
// 落盘后按 rid 可与响应头 X-Request-Id / 前端 errorLog 精确对齐
func ginLogFormatter(p gin.LogFormatterParams) string {
	if p.Latency > time.Minute {
		p.Latency = p.Latency.Truncate(time.Second)
	}
	rid, _ := p.Keys[middleware.GinKeyRequestID].(string)
	return fmt.Sprintf("[GIN] %v | %3d | %13v | %15s | %-7s %#v rid=%s\n%s",
		p.TimeStamp.Format("2006/01/02 - 15:04:05"),
		p.StatusCode,
		p.Latency,
		p.ClientIP,
		p.Method,
		p.Path,
		rid,
		p.ErrorMessage,
	)
}

// slogWriter 将 gin 请求日志桥接到 slog（Info 级别用于请求日志，Error 级别用于错误日志）。
// 落 slog 前过 RedactLogLine 脱敏（P-20261002-95）：gin 访问日志的路径段
// /api/share/:token（撤销/轮换/有效期，含活跃 token）与 query 里的 OAuth
// device_code 都是凭据值，gin v1.12 默认把 RawQuery 一并拼进日志行
type slogWriter struct{ level slog.Level }

func (w *slogWriter) Write(p []byte) (n int, err error) {
	start := time.Now()
	msg := share.RedactLogLine(strings.TrimRight(string(p), "\n\r"))
	if w.level >= slog.LevelError {
		slog.Error("gin", "msg", msg)
	} else {
		slog.Info("gin", "msg", msg)
	}
	// 桥接总耗时（脱敏 + slog 链 + 非阻塞入队）：异步化后不再含磁盘写
	//（P-20261223-3），异常飙高只剩 slog 自身开销一类解释（P-20261124-1 S1④）
	diagnostics.RecordLogBridge(time.Since(start))
	return len(p), nil
}
