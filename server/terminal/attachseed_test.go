package terminal

import (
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
	if _, err := s.AttachReplay(10); !errors.Is(err, ErrAttachReplayUnsupported) {
		t.Fatalf("zero-session AttachReplay err = %v, want ErrAttachReplayUnsupported", err)
	}
}

// ComposeAttachSeed 产出的历史区无裸 LF（CRLF 归一完备性——种子整体对
// convertEol:false 的 xterm 呈现纯线性 CRLF 形态）
func TestComposeAttachSeedAllLFAreCRLF(t *testing.T) {
	seed := ComposeAttachSeed([]byte("h1\nh2\nh3\n"), 2000, []byte("v1\nv2\n"), true, 3, 4)
	if strings.Count(string(seed), "\n") != strings.Count(string(seed), "\r\n") {
		t.Fatalf("bare LF remains in seed: %q", seed)
	}
}
