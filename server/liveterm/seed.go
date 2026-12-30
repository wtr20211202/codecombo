package liveterm

import (
	"bytes"
	"errors"
	"io"

	"codecombo/server/mask"
	"codecombo/server/terminal"
)

// 直播播种分流（P-20261207-1）：种子形态按会话持久性分流，与产品内 attach
// 重连链（CaptureHistory + RedrawClient）语义对齐——
//
//	persistent（tmux）→ AttachReplay 合成种子（历史区线性 CRLF 铺访客主屏
//	  scrollback → 备屏态切 1049 → 可视屏线性 CRLF → 真实光标 CUP）。裸 LF
//	  线性转储直灌 convertEol:false 的 xterm 只下移不回列，「楼梯错位」且全屏
//	  TUI（dsh/claude）备屏场景覆盖全屏、空闲期无重绘永不自愈——案根修面。
//	non-persistent（native）→ CaptureScrollback 环形缓冲原始 \r\n 字节
//	  （本就线性正确，维持现状零改动）。
//
// P-20261216-2 订阅时重播种：访客订阅不再只回 wire 时刻播种的 512KB 尾流，
// 而是每次订阅现场重取整段历史（maxLines=0：tmux 走渲染态全史 -S - 至
// history-limit；native 走整段环形缓冲+偏移对齐）——重绘型输出（claude/Ink
// 行内重绘）下原始字节/原始行口径的尾流只余很少可见历史，渲染态/整段源必须
// 在每次订阅时重取。wire 时刻播种（2000 行）原样保留，职责收窄为已终结馈线
// 的收场重放与取数失败回落。
//
// 失败语义：tmux 任一取数面失败回落空种子=现状不劣化（宁空勿错：空首屏随实时
// 输出正常铺开，错位种子污染整屏且 TUI 空闲期无重绘不自愈）；订阅侧空种子再
// 回落登记时刻保留尾流（liveterm.go Subscribe 同临界区取，零缝）。种子字节过
// 遮蔽链（订阅种子用全新掩码器分片灌入、不 Flush——滞留字节直接丢弃：Flush
// 会在种子末尾把跨「种子/实时」边界的命中补出 ***，实时帧随后再出一次；
// maskAKIA 值段未满时更会回吐 cand 明文构成部分泄露），masker 对 CSI/ESC
// 序列透传，敏感值替换语义不受影响。

// seedLineScanMax 种子头部残行扫描上限（P-20261216-2 S1②）：环起点只保证
// UTF-8 边界（scrollback.go Write 的边界修复只跳 continuation bytes），首行
// 可能是半截——丢弃首个 \n 之前的残行，扫描超上限（超长单行）放弃裁切原样保留
const seedLineScanMax = 64 << 10

// seedFor 取播种字节：persistent 走合成器，non-persistent 维持 CaptureScrollback。
// maxLines<=0 = 整段（订阅重播种传 0；wire 播种传 seedScrollbackLines）；
// histBudget = 历史区字节预算（0=不裁；tmux 在合成前裁历史区，native 回落
// 路径在灌掩码器前裁头）
func seedFor(sess LiveSession, maxLines, histBudget int) []byte {
	seed, err := sess.AttachReplay(maxLines, histBudget)
	switch {
	case err == nil:
		return seed
	case errors.Is(err, terminal.ErrAttachReplayUnsupported):
		// native：环形缓冲 Snapshot 原始字节（\r\n 分隔，访客 xterm 线性铺开正确）。
		// 真会话（offsetHistoryReader 在位）不走此路——Subscribe 经 reseedRing
		// 流式取数；此回落只服务无偏移面的桩/包装会话。
		// 残行裁切只适用整段窗（maxLines<=0 的快照起点仅 UTF-8 边界）；行裁剪
		// 快照（maxLines>0）起点已在行边界，裁了会丢完整首行
		sb, err := sess.CaptureScrollback(maxLines)
		if err != nil {
			return nil
		}
		return cropSeedHead(sb, histBudget, maxLines <= 0)
	default:
		// tmux 播种面失败（display-message/capture exec 竞窗、会话将亡）
		return nil
	}
}

// cropSeedHead 种子头部裁切（行边界优先）：trimPartialLine 时先丢首个 \n 之前的
// 残行（≤64KB 扫描），再按字节预算自头部裁到行首；裁点后无 \n 按 cut 原位保留
// （行完整性优先于预算硬顶，与 terminal.ComposeAttachSeed 的历史区裁切同口径）
func cropSeedHead(b []byte, budget int, trimPartialLine bool) []byte {
	if len(b) == 0 {
		return b
	}
	if trimPartialLine {
		// 残行：环/快照起点只保证 UTF-8 边界，首行可能是半截
		start := 0
		for i := 0; i < len(b) && i < seedLineScanMax; i++ {
			if b[i] == '\n' {
				start = i + 1
				break
			}
		}
		b = b[start:]
	}
	if budget <= 0 || len(b) <= budget {
		return b
	}
	cut := len(b) - budget
	for i := cut; i < len(b); i++ {
		if b[i] == '\n' {
			return b[i+1:]
		}
	}
	return b[cut:]
}

// reseedRing native 环形缓冲的订阅取数（P-20261216-2 S1②/S3）：经
// SnapshotReader(0) 流式迭代（免 ring→flat 整体复制与持锁整段拷贝，Write 不被
// 取数期停摆），返回种子字节与快照终点偏移（偏移对齐阈值 E）。头部残行丢弃 +
// 超预算流式跳过前缀到首个换行（行边界）后再灌掩码器；遮蔽用全新掩码器分片
// 灌入、不 Flush（滞留字节丢弃——与「同一掩码器从种子连续写到实时」逐字节等价：
// 种子覆盖的 E 前字节也经过馈线自身掩码器（wire 播种∪实时流），跨边界命中的
// 滞留前缀由馈线掩码器在实时侧收口，测试 (c) 钉死）
func reseedRing(sess offsetHistoryReader, unfiltered bool, budget int) ([]byte, uint64) {
	r := sess.SnapshotReader(0)
	if r == nil {
		return nil, 0
	}
	end := r.End()
	total := r.Len()
	if total == 0 {
		return nil, 0
	}
	var m *mask.Masker
	var out []byte
	if !unfiltered {
		m = mask.NewMasker()
	}
	buf := make([]byte, 32<<10)
	appendChunk := func(chunk []byte) {
		if m != nil {
			out = append(out, filterMasked(m, chunk)...)
			return
		}
		out = append(out, chunk...)
	}
	// 裁切状态机（两阶段，溢出点按窗口起点绝对计）：
	// 阶段 1 残行丢弃——环起点只保证 UTF-8 边界（scrollback.go Write 的边界修复
	//   只跳 continuation bytes），首个 \n（含）之前的半截行不进种子；扫描超
	//   seedLineScanMax 无 \n = 超长单行，放弃全部裁切（滞留字节原样回吐）。
	// 阶段 2 预算溢出——窗口超 budget 时再跳溢出字节（已扣阶段 1 裁量）；裁点
	//   恰在行边界（最后跳过字节是 \n）即原位收口，落在行中则推进到其后首个
	//   \n；行边界 seedLineScanMax 内不出现则按裁点原位保留（滞留字节回吐，
	//   行完整性优先于预算硬顶的诚实次生代价）
	phase1 := false
	budgetSkip := 0
	if budget > 0 && total > budget {
		budgetSkip = total - budget
	}
	hunt := false
	lastSkipped := byte(0)
	held := make([]byte, 0, seedLineScanMax) // 行界未定时的滞留字节（≤64KB）
	for {
		n, err := r.Next(buf)
		if n > 0 {
			chunk := buf[:n]
			if !phase1 {
				if idx := bytes.IndexByte(chunk, '\n'); idx >= 0 {
					// 残行裁完：滞留 + 首个 \n 一并丢弃
					lineDrop := len(held) + idx + 1
					held = held[:0]
					chunk = chunk[idx+1:]
					phase1 = true
					if budgetSkip > 0 {
						budgetSkip -= lineDrop
						if budgetSkip <= 0 {
							// 行裁切已越过预算裁点：余量全在预算内，无预算裁切
							budgetSkip = 0
						}
					}
				} else {
					held = append(held, chunk...)
					chunk = nil
					if len(held) >= seedLineScanMax {
						// 超长单行：放弃全部裁切，滞留字节原样回吐
						appendChunk(held)
						held = held[:0]
						phase1 = true
						budgetSkip = 0
					}
				}
			}
			for len(chunk) > 0 {
				switch {
				case budgetSkip > 0:
					eat := budgetSkip
					if eat > len(chunk) {
						eat = len(chunk)
					}
					lastSkipped = chunk[eat-1]
					chunk = chunk[eat:]
					budgetSkip -= eat
					if budgetSkip == 0 {
						// 裁点在行边界（刚吞过 \n）即收口；落在行中才找行边界
						hunt = lastSkipped != '\n'
					}
				case hunt:
					if idx := bytes.IndexByte(chunk, '\n'); idx >= 0 {
						held = held[:0]
						hunt = false
						chunk = chunk[idx+1:]
						continue
					}
					held = append(held, chunk...)
					chunk = nil
					if len(held) >= seedLineScanMax {
						appendChunk(held) // 无行边界：按裁点原位保留
						held = held[:0]
						hunt = false
					}
				default:
					appendChunk(chunk)
					chunk = nil
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return nil, 0 // 取数中断：宁空勿错（空种子回落保留尾流）
			}
			break
		}
	}
	if len(held) > 0 {
		// EOF 仍无行边界：滞留字节原样保留
		appendChunk(held)
	}
	return out, end
}

// reseed 订阅时重播种（P-20261216-2 S1）：存活馈线现场重取整段历史做种子。
// 调用方在锁外执行（本方法不取 feed 锁——tmux 三次 exec / 环读取持锁即阻塞
// PTY readLoop 热路径）；返回 (种子, 偏移对齐阈值)。种子按本馈线遮蔽模式遮蔽
// （全新掩码器，不复用馈线自身流式掩码器——其状态处于实时流中位）；未过滤
// 馈线原样拷贝。取数失败/空（tmux 真失败、native 环空）返回 (nil,0)，订阅侧
// 回落保留尾流。会话已不在（sess==nil）同空
func (f *feed) reseed() ([]byte, uint64) {
	f.mu.Lock()
	sess := f.sess
	f.mu.Unlock()
	if sess == nil {
		return nil, 0
	}
	// unfiltered() 构造期定死，读无需锁（字段注记在案）
	unfiltered := f.unfiltered()
	// 环形缓冲在位才走整段环取数：offsetHistoryReader 是结构化接口，tmux 会话
	// 的 *terminal.Session 同样满足（方法挂在结构体上、不按后端分支）——真 tmux
	// 无环（StreamOffset false）必须落回下方 seedFor（AttachReplay 渲染态全史，
	// P-20261216-2 S1① 设计口径）；纯类型断言分流会让 tmux 重播种在真会话上
	// 不可达（SnapshotReader 对 tmux 恒 nil→空种子→尾流回落，两拓扑 e2e 实测）
	if rr, ok := sess.(offsetHistoryReader); ok {
		if _, hasRing := rr.StreamOffset(); hasRing {
			return reseedRing(rr, unfiltered, maxSeedBytes)
		}
	}
	// tmux（AttachReplay 合成种子，预算在合成前裁历史区）/ 无偏移面回落
	// （seedFor 内部对快照裁头）：无偏移可对齐（阈值 0——登记后全部实时块
	// 照常投递，接受毫秒级取数窗口）。遮蔽用全新掩码器分片灌入、不 Flush
	// （滞留字节直接丢弃；跨「种子/实时」边界的滞留前缀由馈线掩码器在实时侧
	// 收口——种子内容同样经过馈线自身掩码器，见 reseedRing 注）
	seed := seedFor(sess, 0, maxSeedBytes)
	if len(seed) == 0 {
		return nil, 0
	}
	if unfiltered {
		return append([]byte(nil), seed...), 0
	}
	m := mask.NewMasker()
	return filterMasked(m, seed), 0
}
