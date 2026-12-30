package terminal

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
)

// attach 链语义的直播种子合成（P-20261207-1）：访客直播首屏播种不再用
// capture-pane 的全量线性转储（裸 LF 分隔、无光标上下文——convertEol:false 的
// 访客 xterm 只下移不回列，整段种子渲染成「楼梯错位」，全屏 TUI 备屏场景覆盖
// 全屏且空闲期无重绘永不自愈），改与产品内 attach 重连链（CaptureHistory +
// RedrawClient，ws_attach.go）同一形态：历史区线性铺主屏 scrollback + 可视屏
// 线性 CRLF + 真实光标落位。纯字节合成面（本文件）与 tmux 取数面
//（backend_tmux.go AttachReplay）分离，合成器可独立单测。
//
// 种子是标准 VT 字节：唯一消费者是访客页 xterm 解析面（SSE tail 帧原样透传），
// 向后兼容天然成立（旧缓存访客页同样受益）；native 后端零改动（环形缓冲
// Snapshot 原始 \r\n 字节本就线性正确，不走合成器）。

// ErrAttachReplayUnsupported 当前会话/后端不支持 attach 链种子合成（native
// 后端无 tmux 备屏态与光标元数据）。调用方据此回落 CaptureScrollback 既有路径
var ErrAttachReplayUnsupported = errors.New("terminal: attach replay not supported by this backend")

// attachReplayer 可选能力接口：仅 tmux backend 实现（参照 Session.Redraw 的
// 可选接口断言先例，PtyBackend 主接口不扩面、native 零触碰）
type attachReplayer interface {
	AttachReplay(spec SessionSpec, maxLines, historyBudget int) ([]byte, error)
}

// AttachReplay 合成 attach 链语义的直播种子字节。tmux（持久化）会话经 backend
// 取备屏态/光标位/历史区/可视屏并按 ComposeAttachSeed 形态合成；native 会话
// 返回 ErrAttachReplayUnsupported（调用方回落 CaptureScrollback）。
// historyBudget = 历史区字节预算（P-20261216-2，0=不裁；超预算自头部按行边界
// 裁历史区，可视屏与光标结构不受伤）
func (s *Session) AttachReplay(maxLines, historyBudget int) ([]byte, error) {
	s.mu.Lock()
	backend := s.backend
	spec := s.spec
	s.mu.Unlock()
	if backend == nil || !backend.IsPersistent() {
		return nil, ErrAttachReplayUnsupported
	}
	ar, ok := backend.(attachReplayer)
	if !ok {
		return nil, ErrAttachReplayUnsupported
	}
	return ar.AttachReplay(spec, maxLines, historyBudget)
}

// ComposeAttachSeed 把 attach 链原料合成为可直接灌进访客 xterm（convertEol:false，
// 同分享访客页构造参）的标准 VT 种子字节。字节形态（立案期台架复验 0/24 行与
// 真屏一致的定案，弃逐行 CUP——CUP 为视口相对寻址，历史重放后会覆写视口尾部
// 历史行）：
//
//	历史区线性 CRLF 归一（裸 LF 只下移不回列=楼梯错位根因；带尾随换行，可视屏
//	从新行起排、历史行完整落进访客主屏 scrollback）
//	备屏态追加 \x1b[?1049h\x1b[H\x1b[2J（先历史后进备屏：TUI 退出时活流 rmcup
//	使访客恢复主屏历史，与主人侧 xterm 语义严格对齐）
//	可视屏逐行 CRLF、末行不带换行（尾随 \r\n 会把视口多滚一行，落位整体下移——
//	台架实测；tmux capture-pane 可视区恒输出整 pane 高度行数、空行也出）
//	真实光标落位 \x1b[{cy+1};{cx+1}H（#{cursor_x}/#{cursor_y} 0 基 → CUP 1 基；
//	其后活流的增量更新相对此位续写，不再错位）
//
// history/visible 为 tmux capture-pane -e -p 转储（裸 LF 分隔）；maxLines>0 时
// 历史区防御性再裁到末尾 maxLines 行（tmux -S 已裁一道，合成器对裁剪自持，
// 不依赖 exec 参数传值）；histBudget = 历史区字节预算（P-20261216-2，0=不裁）：
// 超预算自头部按行边界裁切，可视屏与光标结构不受伤（裁历史不动可视屏）；裁点
// 落在行首（cut 起首个 \n 之后），裁点后无 \n（超长单行）按 cut 原位保留——
// 行完整性优先于预算硬顶，头部残行是诚实的次生代价；altOn = #{alternate_on}；
// cursorX/cursorY = 真实光标位（0 基，负值钳 0）
func ComposeAttachSeed(history []byte, maxLines int, visible []byte, altOn bool, cursorX, cursorY int, histBudget int) []byte {
	seed := make([]byte, 0, len(history)+len(visible)+32)
	seed = append(seed, normalizeCRLF(cropHeadBytes(cropTailLines(history, maxLines), histBudget))...)
	if altOn {
		seed = append(seed, "\x1b[?1049h\x1b[H\x1b[2J"...)
	}
	seed = append(seed, crlfNoTrailing(visible)...)
	if cursorY < 0 {
		cursorY = 0
	}
	if cursorX < 0 {
		cursorX = 0
	}
	return append(seed, fmt.Sprintf("\x1b[%d;%dH", cursorY+1, cursorX+1)...)
}

// cropHeadBytes 历史区字节预算裁切（P-20261216-2 S3）：保留末尾 keep 字节，
// 裁点自头部按行边界裁切——cut = len-keep 恰在行边界（前一字节是 \n）即原位
// 收口；落在行中推进到其后首个 \n 之后（行首，首行完整）；其后无 \n（超长
// 单行）按 cut 原位保留（预算让位行完整性，同 liveterm 原生环流式裁切口径）。
// keep<=0 或 len<=keep 原样返回（0=不裁）
func cropHeadBytes(b []byte, keep int) []byte {
	if keep <= 0 || len(b) <= keep {
		return b
	}
	cut := len(b) - keep
	if cut > 0 && b[cut-1] != '\n' {
		for i := cut; i < len(b); i++ {
			if b[i] == '\n' {
				return b[i+1:]
			}
		}
	}
	return b[cut:]
}

// normalizeCRLF 行分隔裸 LF → CRLF（种子进 convertEol:false 的 xterm，LF 只下
// 移不回列）；已带 \r\n 的输入先归一再展开，绝不产出 \r\r\n
func normalizeCRLF(b []byte) []byte {
	s := bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(s, []byte("\n"), []byte("\r\n"))
}

// crlfNoTrailing 可视屏逐行 CRLF 且剥掉末行换行（只剥一次：tmux 可视区转储
// 每行一行尾 LF，尾随 \r\n 会把访客视口多滚一行）
func crlfNoTrailing(b []byte) []byte {
	return bytes.TrimSuffix(normalizeCRLF(b), []byte("\r\n"))
}

// cropTailLines 保留末尾 maxLines 行（行分隔 LF；尾随 LF 是末行的行尾标记不算
// 独立行、保留原位）。maxLines<=0 或行数不足原样返回（与 capture 的 maxLines
// 语义一致：0=全部）
func cropTailLines(b []byte, maxLines int) []byte {
	if maxLines <= 0 || len(b) == 0 {
		return b
	}
	cuts, idx := 0, -1
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] != '\n' {
			continue
		}
		if i == len(b)-1 {
			continue // 尾随 LF：末行行尾标记，不计行数
		}
		cuts++
		if cuts == maxLines {
			idx = i
			break
		}
	}
	if cuts < maxLines {
		return b
	}
	return b[idx+1:]
}

// parsePaneAttachState 解析 display-message 单命令输出
// （"#{alternate_on} #{cursor_x} #{cursor_y}"，如 "1 12 5"）：备屏态 + 0 基光标位
func parsePaneAttachState(out []byte) (altOn bool, cx, cy int, err error) {
	fields := bytes.Fields(out)
	if len(fields) < 3 {
		return false, 0, 0, fmt.Errorf("tmux attach state malformed: %q", string(out))
	}
	altOn = string(fields[0]) == "1"
	if cx, err = strconv.Atoi(string(fields[1])); err != nil {
		return false, 0, 0, fmt.Errorf("tmux cursor_x malformed: %w", err)
	}
	if cy, err = strconv.Atoi(string(fields[2])); err != nil {
		return false, 0, 0, fmt.Errorf("tmux cursor_y malformed: %w", err)
	}
	if cx < 0 {
		cx = 0
	}
	if cy < 0 {
		cy = 0
	}
	return altOn, cx, cy, nil
}
