package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"codecombo/server/diagnostics"
)

// 日志异步写队列验收（P-20261223-3 S3）：并发生产者行不丢不错、队满丢弃计数
// + 回落补写汇总、stderr 卡死不拖文件、Close 排空在途行、跨日轮转、零值
// handler 可用、探针收到排队时长。
//
// 确定性纪律：与真实消费者 goroutine 赛跑的路径（队满丢弃/汇总行）拆到
// tryEnqueue / logConsumer 单元直调；走真实消费者的用例只断言「不依赖时序
// 竞争输赢」的面（Close 排空后读文件）。涉 os.Stderr 置换的用例必须在恢复
// 变量前等 stderrLoop 退出（stderrDone 回执提供 happens-before，race 下无报警）。

// newDailyTestHandler 独立临时目录的测试 handler（生产前缀同款，复用 readDailyLog）
func newDailyTestHandler(t *testing.T) *dailyHandler {
	t.Helper()
	h := &dailyHandler{logDir: t.TempDir(), prefix: "codecombo", maxAge: 15}
	// Close 幂等：测试体内已显式 Close 时这里是幂等二次调用；Windows 上临时
	// 目录删除要求文件已关，Close 兜在 TempDir 清理之前执行（LIFO）
	t.Cleanup(h.Close)
	return h
}

// swapStderr 把 os.Stderr 换成带排空者的管道（防管道缓冲写满反压消费者）。
// 返回恢复函数；调用方必须保证后台 stderr 消费者已退出（Close 正常回执 stderrDone）
// 再调用，否则与在写 goroutine 构成对 os.Stderr 变量的无同步访问
func swapStderr(t *testing.T) func() {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	orig := os.Stderr
	os.Stderr = w
	go func() { _, _ = io.Copy(io.Discard, r) }() // 恒排空，写端永不反压
	return func() {
		os.Stderr = orig
		w.Close()
		r.Close()
	}
}

// 50 个并发生产者：日志行完整（1000/1000）、同 worker 的 seq 无重无漏
func TestLogQueueConcurrentProducers(t *testing.T) {
	restore := swapStderr(t)
	defer restore()
	h := newDailyTestHandler(t)
	logger := slog.New(h)

	const workers, perWorker = 50, 20
	dropBase := diagnostics.LogDroppedTotal()
	var wg sync.WaitGroup
	for g := 0; g < workers; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				logger.Info(fmt.Sprintf("worker=%d seq=%d payload", g, i))
			}
		}(g)
	}
	wg.Wait()
	h.Close()

	if got := diagnostics.LogDroppedTotal(); got != dropBase {
		t.Fatalf("dropped = %d, want %d (default-cap queue must absorb this load)", got, dropBase)
	}
	body := readDailyLog(t, h.logDir)
	for g := 0; g < workers; g++ {
		for i := 0; i < perWorker; i++ {
			want := fmt.Sprintf("worker=%d seq=%d payload", g, i)
			if n := strings.Count(body, want); n != 1 {
				t.Fatalf("line %q count = %d, want exactly 1", want, n)
			}
		}
	}
}

// 队满丢弃被计数（tryEnqueue 单元：手工小容量队列，不与消费者赛跑）。
// 不用 newDailyTestHandler：没有消费者与文件，清理期 Close 无需白等截止
func TestLogQueueDropCountedWhenFull(t *testing.T) {
	diagnostics.ResetTimelineForTesting()
	h := &dailyHandler{logDir: t.TempDir(), prefix: "codecombo", maxAge: 15}
	h.queue = make(chan logLine, 2) // 手工装配：不起消费者
	for i := 0; i < 2; i++ {
		h.tryEnqueue(logLine{text: fmt.Sprintf("kept-%d", i), at: time.Now()})
	}
	for i := 0; i < 3; i++ {
		h.tryEnqueue(logLine{text: fmt.Sprintf("overflow-%d", i), at: time.Now()})
	}
	if got := diagnostics.LogDroppedTotal(); got != 3 {
		t.Fatalf("dropped = %d, want 3 (queue cap 2, enqueued 5)", got)
	}
}

// 发生过丢弃且队列回落后，消费者补写汇总行（logConsumer 单元直调，确定性）
func TestLogQueueOverflowSummaryLine(t *testing.T) {
	diagnostics.ResetTimelineForTesting()
	h := newDailyTestHandler(t)
	h.stderrQueue = make(chan string, stderrQueueCapacity)
	// 手工开当天文件：绕过消费者 goroutine 直调写路径（零竞争）
	today := time.Now().Format("2006-01-02")
	f, err := os.OpenFile(filepath.Join(h.logDir, "codecombo-"+today+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	h.mu.Lock()
	h.curDate = today
	h.curFile = f
	h.mu.Unlock()

	diagnostics.MarkLogDropped(7)
	s := &logConsumer{}
	s.write(h, logLine{text: "kept-line", at: time.Now()})
	s.reportOverflowIfSettled(h) // 消费者每写一行后的回落检查：队列空=已回落 → 汇总
	s.flush()
	h.closeFile()

	body := readDailyLog(t, h.logDir)
	if !strings.Contains(body, "kept-line") {
		t.Fatalf("kept line missing: %q", body)
	}
	if n := strings.Count(body, "[WARN] log queue overflow: dropped 7 lines"); n != 1 {
		t.Fatalf("overflow summary count = %d, want 1, body %q", n, body)
	}
}

// stderr 被卡死（管道无人读）时文件写不受影响，stderr 队满计入 stderrDropped
// （不进 dropped——行仍在文件里，见 logwrite.go 分账说明）。行数取 600×1KB：
// 远超管道缓冲（≤64KB）+ stderr 队列 256，回显丢弃必然发生。
// Close 对 stderrDone 等满回执余量（stderrLoop 仍卡在写管道）属用例设计
func TestLogQueueStderrBacklogDoesNotBlockFile(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	orig := os.Stderr
	os.Stderr = w // 无排空者：写满管道缓冲后 stderrLoop 卡死
	h := newDailyTestHandler(t)
	logger := slog.New(h)

	const lines = 600
	dropBase := diagnostics.LogDroppedTotal()                // 主队列（真丢失）
	echoBase := diagnostics.LogWriteSnapshot().StderrDropped // stderr 回显
	big := strings.Repeat("x", 1024)
	for i := 0; i < lines; i++ {
		logger.Info(fmt.Sprintf("big-%04d %s", i, big))
	}
	h.Close() // 文件在途行排空；stderrLoop 卡死 → stderrDone 等待超时返回

	// 解堵并等 stderrLoop 退出（happens-before），之后才允许恢复 os.Stderr
	go func() { _, _ = io.Copy(io.Discard, r) }()
	select {
	case <-h.stderrDone:
	case <-time.After(5 * time.Second):
		t.Fatal("stderrLoop did not exit after pipe drain")
	}
	os.Stderr = orig
	w.Close()
	r.Close()

	body := readDailyLog(t, h.logDir)
	for i := 0; i < lines; i++ {
		want := fmt.Sprintf("big-%04d", i)
		if !strings.Contains(body, want) {
			t.Fatalf("file lost line %q — stderr backlog must not affect file writes", want)
		}
	}
	if got := diagnostics.LogDroppedTotal() - dropBase; got != 0 {
		t.Fatalf("main-queue dropped delta = %d, want 0 (600 lines < main cap)", got)
	}
	if got := diagnostics.LogWriteSnapshot().StderrDropped - echoBase; got < 1 {
		t.Fatalf("stderrDropped delta = %d, want >=1 (stderr queue full)", got)
	}
}

// Close 把在途行全部落进文件（异步化的核心验收：发完立即关也不丢）
func TestLogQueueCloseDrainsInFlightLines(t *testing.T) {
	restore := swapStderr(t)
	defer restore()
	h := newDailyTestHandler(t)
	logger := slog.New(h)
	for i := 0; i < 100; i++ {
		logger.Info(fmt.Sprintf("inflight-%03d", i))
	}
	h.Close() // 发完立即关：排空在途行后返回

	body := readDailyLog(t, h.logDir)
	for i := 0; i < 100; i++ {
		want := fmt.Sprintf("inflight-%03d", i)
		if !strings.Contains(body, want) {
			t.Fatalf("in-flight line %q not flushed by Close, body %q", want, body)
		}
	}
}

// 跨日轮转：日期变更即关旧开新，两文件互不串行（logConsumer 单元直调）
func TestLogQueueDailyRotation(t *testing.T) {
	h := newDailyTestHandler(t)
	h.stderrQueue = make(chan string, stderrQueueCapacity)
	yesterday := "2000-01-01"
	f1, err := os.OpenFile(filepath.Join(h.logDir, "codecombo-"+yesterday+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		t.Fatalf("open yesterday log: %v", err)
	}
	if _, err := f1.WriteString("yesterday-line\n"); err != nil {
		t.Fatalf("seed yesterday log: %v", err)
	}
	h.mu.Lock()
	h.curDate = yesterday
	h.curFile = f1
	h.mu.Unlock()

	s := &logConsumer{}
	s.write(h, logLine{text: "rolled-line-1", at: time.Now()})
	s.write(h, logLine{text: "rolled-line-2", at: time.Now()})
	s.flush()
	h.closeFile()

	today := time.Now().Format("2006-01-02")
	todayBody, err := os.ReadFile(filepath.Join(h.logDir, "codecombo-"+today+".log"))
	if err != nil {
		t.Fatalf("read today log: %v", err)
	}
	if !strings.Contains(string(todayBody), "rolled-line-1") || !strings.Contains(string(todayBody), "rolled-line-2") {
		t.Fatalf("today log missing rolled lines: %q", todayBody)
	}
	ydayBody, err := os.ReadFile(filepath.Join(h.logDir, "codecombo-"+yesterday+".log"))
	if err != nil {
		t.Fatalf("read yesterday log: %v", err)
	}
	if string(ydayBody) != "yesterday-line\n" {
		t.Fatalf("yesterday log = %q, want untouched seed", ydayBody)
	}
}

// 零值 handler（level 未注入）照常可用：Enabled 回落 Info，异步链路完整
func TestLogQueueZeroValueHandlerUsable(t *testing.T) {
	h := newDailyTestHandler(t)
	logger := slog.New(h)
	logger.Info("zero-value-ok")
	h.Close()
	if body := readDailyLog(t, h.logDir); !strings.Contains(body, "zero-value-ok") {
		t.Fatalf("zero-value handler line missing: %q", body)
	}
}

// 探针收到排队时长：冲刷批次的 wait = 最早入队行到冲刷开始的排队时长
// （logConsumer 单元直调：入队时刻倒拨 60ms，断言免时序竞争）
func TestLogQueueProbeReceivesQueueWait(t *testing.T) {
	diagnostics.ResetTimelineForTesting()
	h := newDailyTestHandler(t)
	h.stderrQueue = make(chan string, stderrQueueCapacity)
	today := time.Now().Format("2006-01-02")
	f, err := os.OpenFile(filepath.Join(h.logDir, "codecombo-"+today+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	h.mu.Lock()
	h.curDate = today
	h.curFile = f
	h.mu.Unlock()

	s := &logConsumer{}
	s.write(h, logLine{text: "probe-line", at: time.Now().Add(-60 * time.Millisecond)})
	s.flush()
	h.closeFile()

	snap := diagnostics.LogWriteSnapshot()
	if snap.Samples < 1 {
		t.Fatal("probe recorded no flush batch")
	}
	if snap.MaxWaitMS < 50 {
		t.Fatalf("probe maxWaitMs = %d, want >=50 (entry enqueued 60ms ago)", snap.MaxWaitMS)
	}
}

// 序列号在产出（入队）时刻自增——请求 Silent 判定的语义锚点：Handle 返回后
// 立即可见，不等后台落盘（P-20261223-3 S2）
func TestLogQueueEnqueueIncrementsSequence(t *testing.T) {
	h := newDailyTestHandler(t)
	before := diagnostics.LogWriteSequence()
	rec := slog.NewRecord(time.Now(), slog.LevelInfo, "seq-probe", 0)
	if err := h.Handle(context.Background(), rec); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	after := diagnostics.LogWriteSequence()
	if after-before != 1 {
		t.Fatalf("LogWriteSequence delta = %d, want 1 (incremented at enqueue time)", after-before)
	}
	h.Close()
}
