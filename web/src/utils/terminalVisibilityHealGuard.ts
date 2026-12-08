// 可见性自愈去重守卫（P-20261207-2 S3①）：v-show 重显自愈链（fit + refresh +
// 行数抖动 resize + redrawCall）此前每次 IO 翻转无条件全套执行——tmux 会话的
// redrawCall 是 refresh-client 整屏重发，快速切 tab/开合面板时就是肉眼可见的
// 「隔一会闪一下」。本守卫把「同一几何、短时间内、无隐藏期回放」的重显判定为
// 无需自愈，跳过整条链；判定为纯函数（terminalVisibilityHealGuard.test.ts
// 四例守卫），调用方（TerminalPane）只带状态。
//
// 跳过条件——四条全满足才跳，任一不满足全链照旧（宁可多治一次也不吞真自愈）：
//   ① 容器 bbox 与上次自愈相等（几何没变：fit/refresh/抖动全是空转）
//   ② 距上次自愈 <1.5s（同族先例 share 终端 geomTs 抑制窗 400ms〔P-20261123-4〕；
//     本案窗值另定为经验值——面板开合/切 tab 的连击节奏在 1s 量级，400ms 拦不住
//     双击回切，2s 又会跨过「真几何变」的间隔，1.5s 取中）
//   ③ 本次 flushPendingWrites 零积压字节——隐藏期有回放绝不跳：该自愈的存在
//     理由恰是隐藏期写入后的滚动区失步，纯几何去重会把它吞掉（评审必改②）
//   ④ 无 LRU 重挂待办（重挂走全量 scrollback 重放，自愈链是重挂语义的一部分，
//     永不跳）
// 积压字节必须在 flush 调用前取样——flush 后再读恒为 0（评审必改②的测试第
// 3 例守的就是这个时序），调用方注意见 TerminalPane。

/** 去重窗（ms）：见模块头②的经验值论证 */
export const VISIBILITY_HEAL_DEDUP_WINDOW_MS = 1500

/** 容器几何四元组（getBoundingClientRect 的判等子集） */
export interface HealRect {
  left: number
  top: number
  width: number
  height: number
}

/** 调用方持有的去重状态（TerminalPane 每 pane 一份；首自愈前 lastRect=null） */
export interface VisibilityHealGuardState {
  lastHealAt: number
  lastRect: HealRect | null
}

export interface VisibilityHealGuardInput {
  now: number
  rect: HealRect
  state: VisibilityHealGuardState
  /** flush 前取样的隐藏期积压字节（>0 = 隐藏期有回放，绝不跳） */
  pendingBytes: number
  /** 本轮重见是否走了 LRU 重挂链（重挂永不跳） */
  remounted: boolean
}

/** bbox 判等（四元组全等；geometry 相同但位置挪动也算变化——面板拖拽后重显
 *  虽然尺寸没变，fit 重算坐标仍有意义，不冒进吞掉） */
export function healRectEquals(a: HealRect, b: HealRect): boolean {
  return a.left === b.left && a.top === b.top && a.width === b.width && a.height === b.height
}

/** 四条全满足才跳；状态更新由调用方在「执行自愈」分支做（跳过时状态保持，
 *  后续同几何重显继续命中窗口） */
export function shouldSkipVisibilityHeal(input: VisibilityHealGuardInput): boolean {
  if (input.remounted) return false                    // ④ 重挂永不跳
  if (input.pendingBytes > 0) return false             // ③ 隐藏期有回放绝不跳
  if (!input.state.lastRect) return false              // 首次自愈无基线，照旧（fail-open）
  if (input.now - input.state.lastHealAt >= VISIBILITY_HEAL_DEDUP_WINDOW_MS) return false // ② 出窗
  return healRectEquals(input.rect, input.state.lastRect) // ① 几何相等
}
