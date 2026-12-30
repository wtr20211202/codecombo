package liveterm

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"codecombo/server/terminal"
)

// 订阅时重播种（P-20261216-2 S5②）十例：
// (a) 核心回归——标记被尾流淘汰后订阅仍可见；(b) 取数实参 0/2000；
// (c) 遮蔽连续性（种子止于 token 中段，不提前补 ***、不泄露）；(e) 已终结
// 馈线回保留尾流；(f) 取数空回落保留尾流；(g) 取数期馈线替换重验（fail-closed）；
// (h) 偏移对齐——在途块零重复（评审复现实验的回归化）；(i) 分片灌入性能护栏；
// (j) 掩码器互斥（-race）。预算裁切两例（native 环 / tmux 合成）见
// TestReseedRingBudgetCropAtLineBoundary 与 terminal 包 attachseed_test。

// ── 桩：真实环形缓冲会话（offsetHistoryReader 在位，readLoop 同序「先写环后派发」） ──

// ringSession 真实环形缓冲桩：emit 先写环再派发（与 terminal.Session.readLoop
// manager.go 同序）——「已写环、未派发」在途态可由测试精确构造
type ringSession struct {
	*fakeSession
	sb *terminal.ScrollbackBuffer
}

func newRingSession(capacity int) *ringSession {
	return &ringSession{fakeSession: newFakeSession(nil), sb: terminal.NewScrollbackWithCapacity(capacity)}
}

// emitLive 只派发不写环（构造「已写环、未派发」的派发半边）
func (s *ringSession) emitLive(data []byte) {
	s.fakeSession.emit(data)
}

// emitRing 只写环不派发（在途态的写环半边）
func (s *ringSession) emitRing(data []byte) {
	s.sb.Write(data)
}

func (s *ringSession) emit(data []byte) {
	s.sb.Write(data)
	s.fakeSession.emit(data)
}

func (s *ringSession) SnapshotReader(maxLines int) *terminal.ScrollbackReader {
	return s.sb.SnapshotReader(maxLines)
}

func (s *ringSession) StreamOffset() (uint64, bool) {
	return s.sb.Written(), true
}

// ── (a) 核心回归：标记被 512KB 尾流淘汰后，订阅重播种仍取回 ──

func TestReseedSurvivesTailEviction(t *testing.T) {
	// 首行空行是「残行裁切」的牺牲行（整段回看窗起点只保证 UTF-8 边界）
	sess := newFakeSession([]byte("\nboot-line\r\n"))
	sess.setEcho()
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	h.Wire("tok", "s-1", false)
	sess.emit([]byte("MARKER-LINE-42\r\n"))
	// >512KB 填充把标记挤出尾流（768KB，8KB×96）
	filler := bytes.Repeat([]byte("z"), 8<<10)
	for i := 0; i < 96; i++ {
		sess.emit(filler)
	}
	sub, err := h.Subscribe("tok", "s-1", false)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Release()
	if !bytes.Contains(sub.Tail(), []byte("MARKER-LINE-42")) {
		t.Fatalf("reseeded tail lost evicted marker (len=%d)", len(sub.Tail()))
	}
	if !bytes.Contains(sub.Tail(), []byte("zzzz")) {
		t.Fatal("reseeded tail lost latest content")
	}
	if !bytes.Contains(sub.Tail(), []byte("boot-line")) {
		t.Fatal("reseeded tail lost earliest content")
	}
	// 馈线尾流维持有界（内存红线不变——重播种不改变尾流角色）
	h.mu.Lock()
	f := h.feeds["tok"]
	f.mu.Lock()
	tailLen := len(f.tail)
	f.mu.Unlock()
	h.mu.Unlock()
	if tailLen > maxTailBytes {
		t.Fatalf("feed tail = %d bytes, want <= %d", tailLen, maxTailBytes)
	}
}

// ── (b) 取数实参：订阅播种传 0（整段），wire 播种仍传 2000 ──

func TestReseedFetchArgsFullOnSubscribeAnd2000OnWire(t *testing.T) {
	sess := newFakeSession([]byte("sb\r\n"))
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	h.Wire("tok", "s-1", false)
	sub, err := h.Subscribe("tok", "s-1", false)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Release()
	args := sess.captureArgs()
	if len(args) != 2 {
		t.Fatalf("capture args = %v, want [wire %d, subscribe 0]", args, seedScrollbackLines)
	}
	if args[0] != seedScrollbackLines {
		t.Fatalf("wire seed maxLines = %d, want %d", args[0], seedScrollbackLines)
	}
	if args[1] != 0 {
		t.Fatalf("subscribe seed maxLines = %d, want 0 (full history)", args[1])
	}
}

// ── (c) 遮蔽连续性：种子止于 token 中段——Tail 无明文无提前 ***，续发余段
// 「Tail+实时」拼接明文零出现且 *** 恰一次 ──

func TestReseedMaskContinuityAcrossSeedBoundary(t *testing.T) {
	seed := []byte("log start\r\nexport CC_LOCK_TOKEN=sca_half")
	sess := &persistentSession{fakeSession: newFakeSession(nil), seed: seed}
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	// wire 播种让馈线自身掩码器吃到同样内容（滞留 "sca_half" 等余段）
	h.Wire("tok", "s-1", false)
	sub, err := h.Subscribe("tok", "s-1", false)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Release()

	tail := sub.Tail()
	if bytes.Contains(tail, []byte("sca_half")) {
		t.Fatalf("seed-boundary token plaintext leaked into tail: %q", tail)
	}
	if bytes.Contains(tail, []byte("***")) {
		t.Fatalf("mask completed prematurely at seed boundary (flush?): %q", tail)
	}
	if !bytes.Contains(tail, []byte("CC_LOCK_TOKEN=")) {
		t.Fatalf("non-sensitive label damaged: %q", tail)
	}

	// 续发 token 余段：馈线掩码器收口滞留前缀，恰出一次 ***
	sess.emit([]byte("dEEf end\r\n"))
	got := collectFor(t, sub, func(b []byte) bool { return bytes.Contains(b, []byte("end")) })
	joined := append(append([]byte{}, tail...), got...)
	if bytes.Contains(joined, []byte("sca_halfdEEf")) {
		t.Fatalf("token plaintext split across seed/live leaked: %q", joined)
	}
	if n := bytes.Count(joined, []byte("***")); n != 1 {
		t.Fatalf("mask count across boundary = %d, want exactly 1: %q", n, joined)
	}
}

// ── (e) 已终结馈线：回保留尾流、Ended() 真 ──

func TestReseedEndedFeedFallsBackToTail(t *testing.T) {
	sess := newFakeSession([]byte("sb\r\n"))
	sess.setEcho()
	present := map[string]bool{"s-1": true}
	SetSessionLookup(func(id string) LiveSession {
		if present[id] {
			return sess
		}
		return nil
	})
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	h.Wire("tok", "s-1", false)
	sess.emit([]byte("kept-line\r\n"))
	present["s-1"] = false // 会话移除 → 对账终结馈线
	h.reconcile()

	sub, err := h.Subscribe("tok", "s-1", false)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Release()
	if !sub.Ended() {
		t.Fatal("feed for vanished session must report Ended")
	}
	if !bytes.Contains(sub.Tail(), []byte("kept-line")) {
		t.Fatalf("ended feed tail lost preserved content: %q", sub.Tail())
	}
}

// ── (f) 取数为空：回落登记时刻保留尾流（=现状行为，不劣化） ──

func TestReseedEmptyFetchFallsBackToTail(t *testing.T) {
	sess := newFakeSession(nil) // 回看恒空（scrollback nil，取数空）
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	h.Wire("tok", "s-1", false)
	sess.emit([]byte("tail-kept\r\n"))
	sub, err := h.Subscribe("tok", "s-1", false)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Release()
	if sub.Ended() {
		t.Fatal("live feed must not report Ended")
	}
	if !bytes.Contains(sub.Tail(), []byte("tail-kept")) {
		t.Fatalf("empty fetch must fall back to preserved tail: %q", sub.Tail())
	}
}

// ── (g) 取数期间馈线被模式不符替换：按新馈线重来，交付的 Tail 无明文 ──

// blockingSession AttachReplay 可阻塞桩：armed 时首次 maxLines=0 取数阻塞至
// blockSeed 关闭（订阅取数窗口的确定性构造）
type blockingSession struct {
	*fakeSession
	seed      []byte
	blockSeed chan struct{}
	armed     int32
	cmu       sync.Mutex
	calls     int
}

func (s *blockingSession) AttachReplay(maxLines, _ int) ([]byte, error) {
	s.cmu.Lock()
	s.calls++
	s.cmu.Unlock()
	if maxLines == 0 && atomic.CompareAndSwapInt32(&s.armed, 0, 1) {
		<-s.blockSeed
	}
	return s.seed, nil
}

func (s *blockingSession) callCount() int {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	return s.calls
}

func TestReseedFeedReplacedDuringFetch(t *testing.T) {
	seed := []byte("raw password=LeakSeed123\r\n\x1b[1;1H")
	sess := &blockingSession{
		fakeSession: newFakeSession(nil),
		seed:        seed,
		blockSeed:   make(chan struct{}),
	}
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	// 遮蔽馈线 A（订阅模式匹配，取数落 A 上）
	h.Wire("tok", "s-1", false)
	type result struct {
		sub Subscription
		err error
	}
	done := make(chan result, 1)
	go func() {
		sub, err := h.Subscribe("tok", "s-1", false)
		done <- result{sub, err}
	}()
	// 等 AttachReplay 进入阻塞（取数在途）
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && sess.callCount() == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	if sess.callCount() == 0 {
		t.Fatal("subscribe did not reach AttachReplay")
	}
	// 取数在途时改模式重 Wire：A 被未过滤馈线 B 替换
	h.Wire("tok", "s-1", true)
	close(sess.blockSeed) // 放行
	res := <-done
	if res.err != nil {
		t.Fatalf("subscribe: %v", res.err)
	}
	defer res.sub.Release()
	// 重验生效：按最终登记的遮蔽馈线重新取数遮蔽，绝不交付按旧馈线（或未过滤
	// 中间馈线）口径的种子
	if bytes.Contains(res.sub.Tail(), []byte("LeakSeed123")) {
		t.Fatalf("seed fetched on replaced feed leaked plaintext: %q", res.sub.Tail())
	}
	if !bytes.Contains(res.sub.Tail(), []byte("password=***")) {
		t.Fatalf("reseeded tail not masked after feed replacement: %q", res.sub.Tail())
	}
}

// ── (h) 偏移对齐：饱和输出下连续订阅，「Tail+实时」拼接逐块对账零重复 ──

func TestReseedOffsetAlignmentNoDuplicateBlocks(t *testing.T) {
	sess := newRingSession(64 << 10)
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	h.Wire("tok", "s-1", false)
	for i := 0; i < 200; i++ {
		blk := fmt.Sprintf("BLK%03d#", i)
		live := fmt.Sprintf("LIV%03d#", i)
		// 在途态：块已写环、未派发（评审复现重复的精确窗口）
		sess.emitRing([]byte(blk))
		sub, err := h.Subscribe("tok", "s-1", false)
		if err != nil {
			t.Fatalf("subscribe #%d: %v", i, err)
		}
		// 派发在途块：终点 ≤ 订阅快照终点 → 该订阅跳过
		sess.emitLive([]byte(blk))
		// 实时新块：终点 > 快照终点 → 照常投递
		sess.emit([]byte(live))
		got := collectFor(t, sub, func(b []byte) bool { return bytes.Contains(b, []byte(live)) })
		joined := append(append([]byte{}, sub.Tail()...), got...)
		if n := bytes.Count(joined, []byte(blk)); n != 1 {
			t.Fatalf("#%d: in-flight block %q appears %d times in tail+live (want 1)", i, blk, n)
		}
		if n := bytes.Count(joined, []byte(live)); n != 1 {
			t.Fatalf("#%d: live block %q appears %d times (want 1)", i, live, n)
		}
		sub.Release()
	}
}

// ── (i) 分片灌入性能护栏：2MB 经 filter 线性耗时（防 Masker.Write 二次方回潮） ──

func TestFilterChunkedThroughput(t *testing.T) {
	if testing.Short() {
		t.Skip("性能护栏 -short 跳过（分片无关性由 TestMasker_ByteByByteEqualsWhole 与本例非 -short 轮锚定）")
	}
	sess := newFakeSession(nil)
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	h.Wire("tok", "s-1", false)
	h.mu.Lock()
	f := h.feeds["tok"]
	h.mu.Unlock()

	// 2MB 纯负载（无哨兵）：二次方实现 ≈57s，分片实现 ≈0.1s 量级
	big := bytes.Repeat([]byte("a1b2c3d4 "), 256<<10)
	start := time.Now()
	out := f.filter(big)
	elapsed := time.Since(start)
	if len(out) != len(big) {
		t.Fatalf("chunked filter output len = %d, want %d (content damage)", len(out), len(big))
	}
	if elapsed > 8*time.Second {
		t.Fatalf("2MB filter took %v, want <8s (quadratic Masker.Write regression)", elapsed)
	}
}

// ── (j) 掩码器互斥：并发 onOutput（Write）与 end/Unwire（Flush）在 -race 下无告警 ──

func TestMaskerMutexConcurrentWriteFlush(t *testing.T) {
	sess := newFakeSession(nil)
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()

	const tokens = 6
	for i := 0; i < tokens; i++ {
		h.Wire(fmt.Sprintf("tok%d", i), "s-1", false)
	}
	var streamWG sync.WaitGroup
	streamWG.Add(1)
	go func() {
		defer streamWG.Done()
		// 含哨兵的跨分片负载：Write 路径与 Flush 路径在掩码器状态上真竞争
		payload := []byte("password=Val" + strings.Repeat("x", 4000) + "\r\nsca_Tail" + strings.Repeat("y", 4000) + "\r\n")
		for i := 0; i < 300; i++ {
			sess.emit(payload)
		}
	}()
	var endWG sync.WaitGroup
	for i := 0; i < tokens; i++ {
		endWG.Add(1)
		go func(tok string) {
			defer endWG.Done()
			for j := 0; j < 40; j++ {
				h.Unwire(tok)
				h.Wire(tok, "s-1", false)
			}
		}(fmt.Sprintf("tok%d", i))
	}
	endWG.Wait()
	streamWG.Wait()
	h.Stop()
}

// ── reseedRing 裁切单测：预算裁点行边界 / 残行丢弃 / 未过滤直通 ──

func TestReseedRingBudgetCropAtLineBoundary(t *testing.T) {
	sess := newRingSession(64 << 10)
	sess.sb.Write([]byte("l1\nl2\nl3\nl4\nl5\n"))
	// 预算恰好容下末三行（裁点已在行边界）：整三行保留，不越界多裁
	seed, end := reseedRing(sess, false, len("l3\nl4\nl5\n"))
	if want := "l3\nl4\nl5\n"; string(seed) != want {
		t.Fatalf("budget crop = %q, want %q", seed, want)
	}
	if end != uint64(len("l1\nl2\nl3\nl4\nl5\n")) {
		t.Fatalf("end offset = %d, want window end", end)
	}

	// 裁点落在行中：推进到其后首个 \n（行首），种子不超预算
	sess2 := newRingSession(64 << 10)
	sess2.sb.Write([]byte("l1\nabcXYl2\n12345\n"))
	seed, _ = reseedRing(sess2, false, 10)
	if want := "12345\n"; string(seed) != want {
		t.Fatalf("mid-line cut crop = %q, want %q (line-aligned)", seed, want)
	}

	// 裁点后无 \n（超长单行）：按裁点原位保留（行完整性优先于预算硬顶）
	sess3 := newRingSession(64 << 10)
	sess3.sb.Write(append([]byte("head\n"), bytes.Repeat([]byte("x"), 60)...))
	seed, _ = reseedRing(sess3, false, 50)
	if !bytes.HasPrefix(seed, bytes.Repeat([]byte("x"), 50)) {
		t.Fatalf("no-boundary crop must keep from cut verbatim: %q", seed)
	}

	// 预算覆盖全窗：零预算裁切（残行裁切仍然生效——首行被裁，见下一例）
	sess4 := newRingSession(64 << 10)
	sess4.sb.Write([]byte("a\nb\nc\n"))
	seed, _ = reseedRing(sess4, false, 4096)
	if want := "b\nc\n"; string(seed) != want {
		t.Fatalf("no-budget-crop (partial head trimmed) = %q, want %q", seed, want)
	}
}

func TestReseedRingTrimsPartialHeadLine(t *testing.T) {
	sess := newRingSession(64 << 10)
	sess.sb.Write([]byte("half-line\nfull-1\nfull-2\n"))
	seed, end := reseedRing(sess, false, 0)
	if want := "full-1\nfull-2\n"; string(seed) != want {
		t.Fatalf("partial head line must be trimmed: %q, want %q", seed, want)
	}
	if end != uint64(len("half-line\nfull-1\nfull-2\n")) {
		t.Fatalf("end = %d, want window end", end)
	}
}

func TestReseedRingUnfilteredPassthrough(t *testing.T) {
	sess := newRingSession(64 << 10)
	sess.sb.Write([]byte("head\npassword=Plain123\nx\n"))
	seed, _ := reseedRing(sess, true, 0)
	if want := "password=Plain123\nx\n"; string(seed) != want {
		t.Fatalf("unfiltered ring seed = %q, want verbatim %q", seed, want)
	}
	// 遮蔽路径同源比对：敏感值被替换
	seed, _ = reseedRing(sess, false, 0)
	if bytes.Contains(seed, []byte("Plain123")) || !bytes.Contains(seed, []byte("password=***")) {
		t.Fatalf("masked ring seed wrong: %q", seed)
	}
}

// ── (k) 无环 offset 面（真 tmux 形态）：重播种落回 AttachReplay 渲染态全史 ──

// tmuxLikeSession 无环有 offset 面桩：结构化满足 offsetHistoryReader（真 tmux
// 的 *terminal.Session 形态——方法挂在结构体上不按后端分支）但 StreamOffset 恒
// false（tmux 无环）。钉死「环在位才走 reseedRing」分支：纯类型断言分流曾令
// tmux 重播种在真会话上不可达（SnapshotReader 对 tmux 恒 nil→空种子→尾流回落，
// 两拓扑 e2e 实测，P-20261216-2 门禁轮修正）。AttachReplay 按调用序号出种子：
// wire 播种 call-1、订阅重播种 call-2——尾流回落（只含 call-1）过不了断言
type tmuxLikeSession struct {
	*fakeSession
	calls int
}

func (s *tmuxLikeSession) SnapshotReader(int) *terminal.ScrollbackReader { return nil }

func (s *tmuxLikeSession) StreamOffset() (uint64, bool) { return 0, false }

func (s *tmuxLikeSession) AttachReplay(int, int) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return fmt.Appendf(nil, "tmux-replay-call-%d\r\n", s.calls), nil
}

func TestReseedTmuxLikeUsesAttachReplay(t *testing.T) {
	sess := &tmuxLikeSession{fakeSession: newFakeSession(nil)}
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	// 首订阅惰性 Wire：wire 播种（call-1）与订阅重播种（call-2）先后发生
	sub, err := h.Subscribe("tok", "s-1", false)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Release()
	if sub.Ended() {
		t.Fatal("live feed must not report Ended")
	}
	if !bytes.Contains(sub.Tail(), []byte("tmux-replay-call-2")) {
		t.Fatalf("tmux-like reseed must fetch fresh AttachReplay (call-2), tail=%q", sub.Tail())
	}
	if bytes.Contains(sub.Tail(), []byte("call-1")) {
		t.Fatalf("call-1 must not leak: reseed is a fresh fetch, not the wire tail copy: %q", sub.Tail())
	}
	// 偏移阈值 0（tmux 无偏移可对齐）：登记后实时块照常投递
	done := make(chan []byte, 1)
	go func() {
		for chunk := range sub.Live() {
			done <- chunk
			return
		}
	}()
	sess.emit([]byte("tmux-live\r\n"))
	select {
	case chunk := <-done:
		if string(chunk) != "tmux-live\r\n" {
			t.Fatalf("live chunk = %q", chunk)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("live chunk not delivered after tmux-like reseed")
	}
}
