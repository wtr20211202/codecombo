package liveterm

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"codecombo/server/terminal"
)

// 直播种子（P-20261207-1）三层单测：① ComposeAttachSeed 合成器字节形态（LF→CRLF
// 归一 / 备屏头 / 真实光标 CUP / maxLines 裁剪 / 非备屏无 1049 / 末行不带换行）；
// ② seedFor 播种分流（persistent 合成形态 / non-persistent Snapshot 回归锚 /
// tmux 失败空种子）；③ wire→Subscribe 全链（Tail 即合成形态）。
// tmux 真会话双场景比对见 backend_tmux_replay_unix_test.go（Go 侧）与
// share-terminal-live-replay.spec.ts（访客页 xterm 侧，Linux 门控）。

// ── ① ComposeAttachSeed 合成器字节形态 ──

func TestComposeAttachSeedCRLFNormalization(t *testing.T) {
	seed := terminal.ComposeAttachSeed([]byte("l1\nl2\n"), 0, []byte("v1\nv2\n"), false, 0, 0, 0)
	want := "l1\r\nl2\r\n" + "v1\r\nv2" + "\x1b[1;1H"
	if string(seed) != want {
		t.Fatalf("seed = %q, want %q", seed, want)
	}
}

// 已带 \r\n 的输入归一不产出 \r\r\n
func TestComposeAttachSeedNoDoubleCR(t *testing.T) {
	seed := terminal.ComposeAttachSeed([]byte("a\r\nb\r\n"), 0, []byte("c\r\n"), false, 0, 0, 0)
	if bytes.Contains(seed, []byte("\r\r")) {
		t.Fatalf("double CR in seed: %q", seed)
	}
	if string(seed) != "a\r\nb\r\nc"+"\x1b[1;1H" {
		t.Fatalf("seed = %q", seed)
	}
}

// 备屏头序列：先历史（进访客主屏 scrollback）后 \x1b[?1049h\x1b[H\x1b[2J，再可视屏
func TestComposeAttachSeedAltScreenHeader(t *testing.T) {
	seed := terminal.ComposeAttachSeed([]byte("h1\n"), 0, []byte("v1\nv2\n"), true, 10, 5, 0)
	want := "h1\r\n" + "\x1b[?1049h\x1b[H\x1b[2J" + "v1\r\nv2" + "\x1b[6;11H"
	if string(seed) != want {
		t.Fatalf("seed = %q, want %q", seed, want)
	}
}

// 非备屏无 1049（普通 shell 历史直接线性铺开）
func TestComposeAttachSeedNoAltHeaderWhenOff(t *testing.T) {
	seed := terminal.ComposeAttachSeed([]byte("h1\n"), 0, []byte("v1\n"), false, 0, 0, 0)
	if bytes.Contains(seed, []byte("\x1b[?1049")) {
		t.Fatalf("alt-screen header must be absent: %q", seed)
	}
}

// 末行不带换行：尾随 \r\n 会把访客视口多滚一行（台架实测），CUP 前必须无换行
func TestComposeAttachSeedNoTrailingNewline(t *testing.T) {
	for _, alt := range []bool{false, true} {
		seed := terminal.ComposeAttachSeed(nil, 0, []byte("r1\nr2\n"), alt, 0, 0, 0)
		if bytes.HasSuffix(seed, []byte("\r\n")) {
			t.Fatalf("alt=%v: seed ends with CRLF: %q", alt, seed)
		}
		if !bytes.HasSuffix(seed, []byte("r2\x1b[1;1H")) {
			t.Fatalf("alt=%v: visible tail before CUP damaged: %q", alt, seed)
		}
	}
}

// 真实光标落位：#{cursor_x}/#{cursor_y} 0 基 → CUP 1 基（行;列序）
func TestComposeAttachSeedRealCursor(t *testing.T) {
	seed := terminal.ComposeAttachSeed(nil, 0, []byte("v\n"), true, 79, 23, 0)
	if !bytes.HasSuffix(seed, []byte("\x1b[24;80H")) {
		t.Fatalf("cursor CUP missing/misplaced: %q", seed)
	}
	// 负值钳 0（防 tmux 畸形输出把 CUP 变 0 基越界）
	seed = terminal.ComposeAttachSeed(nil, 0, []byte("v\n"), false, -3, -1, 0)
	if !bytes.HasSuffix(seed, []byte("\x1b[1;1H")) {
		t.Fatalf("negative cursor clamp broken: %q", seed)
	}
}

// maxLines 裁剪：历史只留末尾 maxLines 行，裁剪保尾随换行（可视屏从新行起排）
func TestComposeAttachSeedMaxLinesCrop(t *testing.T) {
	history := []byte("old1\nold2\nold3\nmid\nnew1\nnew2\n")
	seed := terminal.ComposeAttachSeed(history, 3, nil, false, 0, 0, 0)
	if strings.Contains(string(seed), "old") {
		t.Fatalf("crop must drop head lines: %q", seed)
	}
	if string(seed) != "mid\r\nnew1\r\nnew2\r\n"+"\x1b[1;1H" {
		t.Fatalf("seed = %q", seed)
	}
	// 不足 maxLines 原样保留
	seed = terminal.ComposeAttachSeed([]byte("only\n"), 10, nil, false, 0, 0, 0)
	if string(seed) != "only\r\n"+"\x1b[1;1H" {
		t.Fatalf("seed = %q", seed)
	}
	// maxLines=0 = 全部（capture 语义对齐）
	seed = terminal.ComposeAttachSeed(history, 0, nil, false, 0, 0, 0)
	if !bytes.Contains(seed, []byte("old1")) {
		t.Fatalf("maxLines=0 must keep all: %q", seed)
	}
}

// 空历史 + 备屏：切进全新备屏重画可视屏（TUI 开启后才分享的场景，无历史可铺）
func TestComposeAttachSeedEmptyHistoryAlt(t *testing.T) {
	seed := terminal.ComposeAttachSeed(nil, 2000, []byte("t1\n"), true, 2, 1, 0)
	if !bytes.HasPrefix(seed, []byte("\x1b[?1049h")) {
		t.Fatalf("alt seed must start with 1049 header: %q", seed)
	}
	if string(seed) != "\x1b[?1049h\x1b[H\x1b[2J"+"t1"+"\x1b[2;3H" {
		t.Fatalf("seed = %q", seed)
	}
}

// ── ② seedFor 播种分流 ──

// persistentSession tmux 形态桩：AttachReplay 返回可编程合成种子
type persistentSession struct {
	*fakeSession
	seed    []byte
	seedErr error
	calls   int
	maxSeen []int
}

func (s *persistentSession) AttachReplay(maxLines, _ int) ([]byte, error) {
	s.calls++
	s.maxSeen = append(s.maxSeen, maxLines)
	if s.seedErr != nil {
		return nil, s.seedErr
	}
	return s.seed, nil
}

// persistent 桩：播种取合成形态（不再调 CaptureScrollback）
func TestSeedForPersistentUsesAttachReplay(t *testing.T) {
	sess := &persistentSession{
		fakeSession: newFakeSession([]byte("native-scrollback")),
		seed:        []byte("hist\r\n\x1b[?1049h\x1b[H\x1b[2Jscreen\x1b[5;7H"),
	}
	got := seedFor(sess, 2000, maxSeedBytes)
	if string(got) != string(sess.seed) {
		t.Fatalf("seed = %q, want composed form %q", got, sess.seed)
	}
	if sess.calls != 1 {
		t.Fatalf("AttachReplay calls = %d, want 1", sess.calls)
	}
}

// non-persistent 桩（fakeSession 默认）：回落 CaptureScrollback（回归锚——native
// 原始 \r\n 字节本就正确，本案零改动面）
func TestSeedForNativeFallsBackToCaptureScrollback(t *testing.T) {
	sess := newFakeSession([]byte("native\r\nscreen\r\n"))
	got := seedFor(sess, 2000, maxSeedBytes)
	if string(got) != "native\r\nscreen\r\n" {
		t.Fatalf("seed = %q, want scrollback passthrough", got)
	}
}

// tmux 合成面失败（exec 竞窗/会话将亡）：宁空勿错——错位种子污染整屏且 TUI
// 空闲期无重绘不自愈，空首屏随实时输出正常铺开
func TestSeedForTmuxFailureYieldsEmpty(t *testing.T) {
	sess := &persistentSession{
		fakeSession: newFakeSession([]byte("must-not-fall-back")),
		seedErr:     errors.New("tmux display-message: exited"),
	}
	if got := seedFor(sess, 2000, maxSeedBytes); got != nil {
		t.Fatalf("seed = %q, want nil (empty seed on tmux failure)", got)
	}
}

// ── ③ wire→Subscribe 全链：Tail 即种子形态 ──

// persistent 会话订阅尾流 = 遮蔽化后的合成种子（字节形态保真——合成器产物是
// 标准 VT，遮蔽器对 CSI/ESC 透传）
func TestWirePersistentSeedTailIsComposedForm(t *testing.T) {
	composed := "hist-a\r\nhist-b\r\n\x1b[?1049h\x1b[H\x1b[2Jrow-1\r\nrow-2\x1b[1;1H"
	sess := &persistentSession{fakeSession: newFakeSession(nil), seed: []byte(composed)}
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	h.Wire("tok-seed", "s-1", false)
	sub, err := h.Subscribe("tok-seed", "s-1", false)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Release()
	if string(sub.Tail()) != composed {
		t.Fatalf("tail = %q, want composed seed %q", sub.Tail(), composed)
	}
}

// 遮蔽馈线的种子同样过遮蔽链：种子夹带敏感值照样替换（CUP/1049 序列透传不破遮蔽）
func TestWirePersistentSeedGoesThroughMask(t *testing.T) {
	composed := "export CC_LOCK_TOKEN=sca_seedmask0000000000000000ab\r\n\x1b[?1049h\x1b[H\x1b[2Jv\x1b[1;1H"
	sess := &persistentSession{fakeSession: newFakeSession(nil), seed: []byte(composed)}
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	h.Wire("tok-seed-mask", "s-1", false)
	sub, err := h.Subscribe("tok-seed-mask", "s-1", false)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Release()
	if bytes.Contains(sub.Tail(), []byte("sca_seedmask")) {
		t.Fatalf("sensitive seed leaked past masker: %q", sub.Tail())
	}
	if !bytes.Contains(sub.Tail(), []byte("\x1b[?1049h\x1b[H\x1b[2J")) {
		t.Fatalf("alt header lost through masker: %q", sub.Tail())
	}
	if !bytes.Contains(sub.Tail(), []byte("CC_LOCK_TOKEN=***")) {
		t.Fatalf("masked form missing: %q", sub.Tail())
	}
}

// non-persistent 会话全链回归锚：Tail 维持 Snapshot 形态（原生 \r\n 原样进尾流）。
// 首行 sb-0 是「残行裁切」的牺牲行——整段窗（maxLines=0）的回看起点只保证
// UTF-8 边界，首个 \n 之前的半截行不进种子（P-20261216-2 S1②）
func TestWireNonPersistentSeedTailIsSnapshot(t *testing.T) {
	sess := newFakeSession([]byte("sb-0\r\nsb-1\r\nsb-2\r\n"))
	SetSessionLookup(func(string) LiveSession { return sess })
	t.Cleanup(func() { SetSessionLookup(nil) })
	h := NewHub()
	t.Cleanup(h.Stop)

	h.Wire("tok-native", "s-1", false)
	sub, err := h.Subscribe("tok-native", "s-1", false)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Release()
	if !bytes.Contains(sub.Tail(), []byte("sb-1\r\nsb-2\r\n")) {
		t.Fatalf("tail lost native snapshot form: %q", sub.Tail())
	}
	if bytes.Contains(sub.Tail(), []byte("sb-0")) {
		t.Fatalf("partial head line must be trimmed from reseeded seed: %q", sub.Tail())
	}
}
