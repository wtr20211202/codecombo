package liveterm

import (
	"errors"

	"codecombo/server/terminal"
)

// 直播播种分流（P-20261207-1）：访客首屏由 wire() 播种，种子形态按会话持久性
// 分流，与产品内 attach 重连链（CaptureHistory + RedrawClient）语义对齐——
//
//	persistent（tmux）→ AttachReplay 合成种子（历史区线性 CRLF 铺访客主屏
//	  scrollback → 备屏态切 1049 → 可视屏线性 CRLF → 真实光标 CUP）。裸 LF
//	  线性转储直灌 convertEol:false 的 xterm 只下移不回列，「楼梯错位」且全屏
//	  TUI（dsh/claude）备屏场景覆盖全屏、空闲期无重绘永不自愈——本案根修面。
//	non-persistent（native）→ CaptureScrollback 环形缓冲原始 \r\n 字节
//	  （本就线性正确，维持现状零改动）。
//
// 失败语义：tmux 任一取数面失败回落空种子=现状不劣化（宁空勿错：空首屏随实时
// 输出正常铺开，错位种子污染整屏且 TUI 空闲期无重绘不自愈）；EventSource 重连
// 重播种天然自愈。种子字节过 f.filter 遮蔽链（liveterm.go wire 同序），masker
// 对 CSI/ESC 序列透传，敏感值替换语义不受影响。

// seedFor 取订阅播种字节：persistent 走合成器，non-persistent 维持 CaptureScrollback
func seedFor(sess LiveSession, maxLines int) []byte {
	seed, err := sess.AttachReplay(maxLines)
	switch {
	case err == nil:
		return seed
	case errors.Is(err, terminal.ErrAttachReplayUnsupported):
		// native：环形缓冲 Snapshot 原始字节（\r\n 分隔，访客 xterm 线性铺开正确）
		sb, err := sess.CaptureScrollback(maxLines)
		if err != nil {
			return nil
		}
		return sb
	default:
		// tmux 播种面失败（display-message/capture exec 竞窗、会话将亡）
		return nil
	}
}
