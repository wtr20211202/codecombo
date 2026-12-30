//go:build !windows

package terminal

// AttachReplay 真会话取数面回归（P-20261207-1 S3③ Go 侧）：真实 tmux 会话双场景
// 断言种子合成器的输入端假设与输出形态——
//
//	备屏 TUI（绝对定位重绘）：1049 头序列、历史在头之前、真实光标 CUP 与
//	display-message 探针一致；
//	非备屏普通 shell（带 N 行历史）：无 1049、CRLF 归一、可视屏逐行与
//	capture-pane -p 真屏比对（末 24 行）、scrollback 连续性（首屏外历史行仍在种子内）；
//	核死假设：capture-pane 无 -S 恒输出整 pane 高度行数（空行也出）。
//
// 访客页 xterm 解析面的端到端比对（headless 浏览器同参）见
// web/e2e/specs/share-terminal-live-replay.spec.ts（serverIsLinux 门控）。
// Windows 侧无 tmux（native 零改动面），整文件跳过。

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"codecombo/server/filestore"
	"codecombo/server/store"
)

var seedCUPRe = regexp.MustCompile(`\x1b\[[0-9;]*H$`)

// newSeedTmuxSession 起一个真实 tmux 会话（bash，钉栅格 100×24），返回取数面
func newSeedTmuxSession(t *testing.T, id string) (*tmuxBackend, SessionSpec, ptyConn) {
	t.Helper()
	if !isTmuxAvailable() {
		t.Skip("tmux unavailable (<3.3 or not installed)")
	}
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available in PATH")
	}
	store.SetDefault(store.New(filestore.New(t.TempDir())))
	t.Cleanup(func() { store.SetDefault(nil) })

	b, ok := newTmuxBackend().(*tmuxBackend)
	if !ok {
		t.Skip("tmux backend factory unavailable")
	}
	spec := SessionSpec{
		ID: id, Name: id, ProjectID: "repro-attachseed",
		Shell: bashPath, Dir: t.TempDir(),
		TmuxName: computeTmuxSessionName("repro-attachseed-" + id),
	}
	conn, err := b.Create(spec)
	if err != nil {
		t.Skipf("real pty unavailable: %v", err)
	}
	t.Cleanup(func() {
		_ = b.Kill(conn, spec)
	})
	if err := b.Resize(conn, spec, 24, 100); err != nil {
		t.Fatalf("resize: %v", err)
	}
	time.Sleep(500 * time.Millisecond) // attach 尺寸同步 + shell 起始
	return b, spec, conn
}

// waitPaneContains 轮询可视区直到出现 needle（shell/TUI 绘制秒级抖动）
func waitPaneContains(t *testing.T, spec SessionSpec, needle string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, err := capturePaneFor(spec, 0, false)
		if err == nil && strings.Contains(string(out), needle) {
			time.Sleep(400 * time.Millisecond) // 绘制收尾静置（prompt/备屏稳定）
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timeout waiting %q in pane visible screen", needle)
}

// pinVisibleHeight 核死「capture-pane 无 -S 恒输出整 pane 高度行数、空行也出」
// 假设（合成器可视屏落位依赖：末 24 行=可视屏、CUP 视口相对寻址不覆写历史）
func pinVisibleHeight(t *testing.T, spec SessionSpec, rows int) {
	t.Helper()
	out, err := capturePaneFor(spec, 0, false)
	if err != nil {
		t.Fatalf("capture visible: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != rows {
		t.Fatalf("visible capture lines = %d, want pane height %d (compose assumption)", len(lines), rows)
	}
}

// stripANSI 剥 ANSI 转义（种子可视屏带 -e 的 SGR，真屏比对用纯文本形态）
func stripANSI(s string) string {
	s = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(s, "")
	return regexp.MustCompile(`\x1b\][^\x07]*\x07`).ReplaceAllString(s, "")
}

// 备屏 TUI：绝对定位重绘的整屏落在 1049 头之后、主屏历史（滚出可视区的标记行）
// 在头之前、种子光标落位与 display-message 探针一致（真实光标而非归零/行尾）
func TestAttachReplayRealTmuxAltScreen(t *testing.T) {
	b, spec, conn := newSeedTmuxSession(t, "seed-alt")

	// 先铺 30 行历史（>24 行可视区，前几行滚进主屏 history 区）再进 TUI——
	// tmux 备屏态下 capture -E -1 取的是主屏 history 区（可视区下不重复出现，
	// 实测锚定）：刚起的新会话该区为空，「先历史后 1049」须有真历史可断
	var sb strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&sb, "echo SEEDALT-%02d\n", i)
	}
	if _, err := conn.Write([]byte(sb.String())); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitPaneContains(t, spec, "SEEDALT-30", 15*time.Second)

	// 备屏 TUI（绝对定位重绘 30 轮）：三行内容钉在钉死栅格位
	tui := `printf '\033[?1049h'; for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30; do printf '\033[H\033[2J\033[3;1HTUI-SEED-ROW3\033[8;1HTUI-SEED-ROW8\033[12;40HTUI-SEED-ANCHOR'; sleep 1; done`
	if _, err := conn.Write([]byte(tui + "\r")); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitPaneContains(t, spec, "TUI-SEED-ROW8", 15*time.Second)
	pinVisibleHeight(t, spec, 24)

	seed, err := b.AttachReplay(spec, 2000, 0)
	if err != nil {
		t.Fatalf("AttachReplay: %v", err)
	}
	s := string(seed)

	head := "\x1b[?1049h\x1b[H\x1b[2J"
	hi := strings.Index(s, head)
	if hi < 0 {
		t.Fatalf("alt header missing: seed=%q", truncateSeed(s))
	}
	// 主屏历史在备屏头之前（SEEDALT-01 已滚进 history 区——先历史后 1049，
	// TUI 退出 rmcup 时访客主屏恢复这段历史，与主人侧 xterm 语义对齐）
	if !strings.Contains(s[:hi], "SEEDALT-01\r\n") {
		t.Fatalf("main-screen history before 1049 missing: %q", truncateSeed(s[:hi]))
	}
	// 可视屏在备屏头之后逐行 CRLF：TUI 三行内容在场，且其 LF 全为 CRLF
	if !strings.Contains(s[hi:], "TUI-SEED-ROW3\r\nTUI-SEED-ROW8") &&
		!strings.Contains(s[hi:], "TUI-SEED-ROW3") {
		t.Fatalf("visible TUI rows missing after header: %q", truncateSeed(s[hi:]))
	}
	if strings.Count(s, "\n") != strings.Count(s, "\r\n") {
		t.Fatalf("bare LF remains in seed: %q", truncateSeed(s))
	}
	// 末行不带换行：CUP 前紧贴可见字符（尾随 \r\n 会多滚一行）
	if strings.HasSuffix(s, "\r\n") {
		t.Fatalf("seed ends with CRLF: %q", truncateSeed(s))
	}
	// 真实光标落位 = display-message 探针（TUI 末次 printf 后光标钉在第 12 行，
	// 不落屏首/屏尾——证明「真实光标重放」而非退化归零）
	_, _, cy, err := paneAttachState(spec)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if cy != 11 {
		t.Fatalf("probe cursor_y = %d, want 11 (TUI-SEED-ANCHOR row 12)", cy)
	}
	wantCUP := fmt.Sprintf("\x1b[%d;%dH", cy+1, 55) // col 40 + 15 字符 = 1 基 55
	if !strings.HasSuffix(s, wantCUP) {
		t.Fatalf("seed cursor = %q, want suffix %q (probe cy=%d)", s[len(s)-12:], wantCUP, cy)
	}
}

// 非备屏普通 shell：30 行标记（>24 行进 scrollback）→ 无 1049、CRLF 归一、
// 末 24 行与 capture-pane -p 真屏逐行一致、首行标记（已滚出可视屏）仍在种子内
// （scrollback 连续性——可视屏线性追加不覆写历史）
func TestAttachReplayRealTmuxNormalShell(t *testing.T) {
	b, spec, conn := newSeedTmuxSession(t, "seed-norm")

	var sb strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&sb, "echo SEEDNORM-%02d\n", i)
	}
	if _, err := conn.Write([]byte(sb.String())); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitPaneContains(t, spec, "SEEDNORM-30", 15*time.Second)
	pinVisibleHeight(t, spec, 24)

	seed, err := b.AttachReplay(spec, 2000, 0)
	if err != nil {
		t.Fatalf("AttachReplay: %v", err)
	}
	s := string(seed)
	if strings.Contains(s, "\x1b[?1049") {
		t.Fatalf("main-screen session must not carry alt header: %q", truncateSeed(s))
	}
	if !strings.Contains(s, "SEEDNORM-01\r\n") {
		t.Fatalf("scrollback history line (SEEDNORM-01) lost from seed: %q", truncateSeed(s))
	}
	// CRLF 归一完备
	if strings.Count(s, "\n") != strings.Count(s, "\r\n") {
		t.Fatalf("bare LF remains in seed: %q", truncateSeed(s))
	}
	// 光标落位后缀形态 + 真屏比对：剥 CUP 后末 24 行 == capture-pane -p（纯文本，
	// 右端截齐——tmux 行尾填充与 SGR 差异不参与比对）
	loc := seedCUPRe.FindStringIndex(s)
	if loc == nil {
		t.Fatalf("cursor CUP missing at tail: %q", truncateSeed(s))
	}
	body := stripANSI(s[:loc[0]])
	bodyLines := strings.Split(body, "\r\n")
	if len(bodyLines) < 24 {
		t.Fatalf("seed body lines = %d, want >= history+24: %q", len(bodyLines), truncateSeed(s))
	}
	real, err := runTmuxFor(spec, "capture-pane", "-t", spec.TmuxName, "-p")
	if err != nil {
		t.Fatalf("capture-pane -p: %v", err)
	}
	realLines := strings.Split(strings.TrimSuffix(string(real), "\n"), "\n")
	if len(realLines) != 24 {
		t.Fatalf("real screen lines = %d, want 24", len(realLines))
	}
	tail := bodyLines[len(bodyLines)-24:]
	for i := 0; i < 24; i++ {
		if strings.TrimRight(tail[i], " ") != strings.TrimRight(realLines[i], " ") {
			t.Fatalf("viewport row %d mismatch:\n seed: %q\n real: %q", i+1,
				truncateSeed(tail[i]), truncateSeed(realLines[i]))
		}
	}
}

// Session 级转发（manager 会话 → IsPersistent → backend 能力）：真实 tmux 会话上
// Session.AttachReplay 返回合成字节（可选接口断言命中）
func TestSessionAttachReplayForwardsOnRealTmux(t *testing.T) {
	if !isTmuxAvailable() {
		t.Skip("tmux unavailable (<3.3 or not installed)")
	}
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available in PATH")
	}
	t.Setenv("SHELL", bashPath) // getShell() 取 $SHELL——钉 bash 免环境漂移
	store.SetDefault(store.New(filestore.New(t.TempDir())))
	t.Cleanup(func() { store.SetDefault(nil) })
	cfg := store.Get().Settings.Get()
	if cfg == nil {
		t.Fatal("settings not initialized")
	}
	cfg.Server.TerminalBackend = "tmux"
	if err := store.Get().Settings.Save(); err != nil {
		t.Fatal(err)
	}

	s, err := DefaultManager.CreateSession("attachseed-fwd", "repro", t.TempDir(), "", false)
	if err != nil {
		t.Skipf("real pty unavailable: %v", err)
	}
	t.Cleanup(func() { DefaultManager.CloseSession(s.ID) })
	if !s.IsPersistent() {
		t.Fatal("tmux session must be persistent")
	}
	time.Sleep(800 * time.Millisecond) // shell 起始
	seed, err := s.AttachReplay(2000, 0)
	if err != nil {
		t.Fatalf("Session.AttachReplay: %v", err)
	}
	if len(seed) == 0 || !seedCUPRe.Match(seed) {
		t.Fatalf("session seed missing cursor CUP: %q", truncateSeed(string(seed)))
	}
}

// truncateSeed 断言消息里种子截尾（整屏字节太长，报告只要可定位的头部/尾部）
func truncateSeed(s string) string {
	if len(s) <= 160 {
		return s
	}
	return s[:120] + "…" + s[len(s)-36:]
}
