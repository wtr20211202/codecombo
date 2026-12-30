package terminal

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// attach 种子合成面单测（平台无关）：display-message 解析与 Session 级能力门。
// 合成器字节形态断言见 liveterm/seed_test.go（P-20261207-1 S3① 指定落位）；
// tmux 真会话取数面见 backend_tmux_replay_unix_test.go（Linux 门控）。

func TestParsePaneAttachState(t *testing.T) {
	alt, cx, cy, err := parsePaneAttachState([]byte("1 12 5\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !alt || cx != 12 || cy != 5 {
		t.Fatalf("alt=%v cx=%d cy=%d, want true/12/5", alt, cx, cy)
	}
	alt, cx, cy, err = parsePaneAttachState([]byte("0 0 0"))
	if err != nil || alt || cx != 0 || cy != 0 {
		t.Fatalf("main screen: alt=%v cx=%d cy=%d err=%v", alt, cx, cy, err)
	}
	// 畸形输出必须报错（调用方回落空种子，不得产出错误落位）
	if _, _, _, err := parsePaneAttachState([]byte("garbage")); err == nil {
		t.Fatal("malformed state must error")
	}
	if _, _, _, err := parsePaneAttachState(nil); err == nil {
		t.Fatal("empty state must error")
	}
	// 负值钳 0（tmux 不会上报，防御性）
	_, cx, cy, err = parsePaneAttachState([]byte("0 -1 -2"))
	if err != nil || cx != 0 || cy != 0 {
		t.Fatalf("negative clamp: cx=%d cy=%d err=%v", cx, cy, err)
	}
}

// 非 persistent 后端（native/无 backend）必须报 ErrAttachReplayUnsupported——
// liveterm.seedFor 据此回落 CaptureScrollback（native 原始 \r\n 字节零改动面）
func TestSessionAttachReplayUnsupportedWithoutBackend(t *testing.T) {
	var s Session
	if _, err := s.AttachReplay(10, 0); !errors.Is(err, ErrAttachReplayUnsupported) {
		t.Fatalf("zero-session AttachReplay err = %v, want ErrAttachReplayUnsupported", err)
	}
}

// ComposeAttachSeed 产出的历史区无裸 LF（CRLF 归一完备性——种子整体对
// convertEol:false 的 xterm 呈现纯线性 CRLF 形态）
func TestComposeAttachSeedAllLFAreCRLF(t *testing.T) {
	seed := ComposeAttachSeed([]byte("h1\nh2\nh3\n"), 2000, []byte("v1\nv2\n"), true, 3, 4, 0)
	if strings.Count(string(seed), "\n") != strings.Count(string(seed), "\r\n") {
		t.Fatalf("bare LF remains in seed: %q", seed)
	}
}

// 历史区字节预算裁切（P-20261216-2 S3 (d)）：裁切发生在合成前——超预算时
// 历史区自头部按行边界裁、裁点行首，可视屏与光标结构完整；budget=0 不裁；
// 裁点后无 \n（超长单行）按 cut 原位保留
func TestComposeAttachSeedHistoryBudgetCrop(t *testing.T) {
	history := []byte("h1\nh2\nh3\n")
	// 裁掉 h1：预算恰好容下 h2/h3，裁点落在行首
	seed := ComposeAttachSeed(history, 0, []byte("v1\n"), false, 0, 0, len("h2\nh3\n"))
	if strings.Contains(string(seed), "h1") {
		t.Fatalf("budget crop must drop head lines: %q", seed)
	}
	if want := "h2\r\nh3\r\nv1\x1b[1;1H"; string(seed) != want {
		t.Fatalf("seed = %q, want %q (visible+cursor intact)", seed, want)
	}
	// budget=0：不裁
	seed = ComposeAttachSeed(history, 0, nil, false, 0, 0, 0)
	if !bytes.Contains(seed, []byte("h1")) {
		t.Fatalf("budget=0 must keep all history: %q", seed)
	}
	// 预算大于转储：原样
	seed = ComposeAttachSeed(history, 0, nil, false, 0, 0, 4096)
	if !bytes.Contains(seed, []byte("h1")) {
		t.Fatalf("budget >= dump must keep all: %q", seed)
	}
	// 超长单行（裁点后无 \n）：按 cut 原位保留（行完整性优先于预算硬顶）
	single := append([]byte("header\n"), bytes.Repeat([]byte("x"), 100)...)
	seed = ComposeAttachSeed(single, 0, nil, false, 0, 0, 50)
	if !bytes.HasPrefix(seed, bytes.Repeat([]byte("x"), 50)) {
		t.Fatalf("no-boundary crop must keep from cut point verbatim: %q", seed)
	}
	// 备屏头与光标不受伤（预算极小时可视屏仍完整）
	seed = ComposeAttachSeed(history, 0, []byte("v1\nv2\n"), true, 5, 6, 1)
	if !bytes.Contains(seed, []byte("\x1b[?1049h\x1b[H\x1b[2J")) {
		t.Fatalf("alt-screen header lost under budget crop: %q", seed)
	}
	if !bytes.HasSuffix(seed, []byte("v2\x1b[7;6H")) {
		t.Fatalf("visible screen/cursor damaged under budget crop: %q", seed)
	}
}
