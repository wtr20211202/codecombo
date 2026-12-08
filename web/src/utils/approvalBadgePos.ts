import { ref } from 'vue'
import { safeStorage } from './storage'

/**
 * 放行徽标收起色点位置（P-20261203-2）：色点可拖动自选摆放防遮挡重要内容，
 * 位置设备本地记忆——车道 ③ localStorage 键控面轨（`sc.<域>.<含义>` 约定，
 * 换浏览器/换机器不跟随；登记 uiStateLanes.json `ls.approvalBadge.pos` 行）。
 * 落盘内容仅视口坐标 {x,y}，非敏感。
 *
 * 单模块收口读写的原因：写端有两处——ApprovalModeBadge（拖动落定）与设置→
 * 通用「复位色点位置」（GeneralSettings 清除）——共享同一个模块级 ref 才能
 * 让复位即时反映到在场色点（不靠 window 事件桥）；键面单点定义防字面量漂移
 * （sc.agentTerminal.ballPos 悬浮球位置同形先例）。
 */
export const APPROVAL_BADGE_POS_KEY = 'sc.approvalBadge.pos'

/** 色点钮渲染直径（ApprovalModeBadge .aprv-allow-dotbtn 24px 最小命中区），
 * 视口钳制按此尺寸留边——CSS 若调整需同步 */
export const APPROVAL_BADGE_DOT_PX = 24

/** 视口钳制边距（px）：拖动落位、记忆位渲染共用（悬浮球 clampPos 同款留 4px） */
const VIEWPORT_MARGIN_PX = 4

export interface BadgePos { x: number; y: number }

/** 锚点左上角坐标钳制在视口内（含 4px 边距）：落位与渲染恒钳制——渲染侧
 * 复钳是窗口 resize 后记忆位出界的廉价自愈，无需监听 resize 事件 */
export function clampBadgePos(p: BadgePos): BadgePos {
  const m = VIEWPORT_MARGIN_PX
  return {
    x: Math.min(Math.max(p.x, m), Math.max(m, window.innerWidth - APPROVAL_BADGE_DOT_PX - m)),
    y: Math.min(Math.max(p.y, m), Math.max(m, window.innerHeight - APPROVAL_BADGE_DOT_PX - m)),
  }
}

/** 读取落盘位置（形状防御：脏 JSON/非有限数坐标当未设置；出界值钳回视口）。
 *  导出供测试与潜在重读面使用；模块 ref 初始化走同一函数 */
export function loadBadgePos(): BadgePos | null {
  try {
    const raw = safeStorage.getItem(APPROVAL_BADGE_POS_KEY)
    if (!raw) return null
    const p = JSON.parse(raw) as BadgePos
    if (p && Number.isFinite(p.x) && Number.isFinite(p.y)) return clampBadgePos(p)
  } catch { /* 损坏即当未设置（回默认锚点） */ }
  return null
}

/** 位置单一事实源（模块级 ref）：null = 未拖动过，走右下角默认锚点
 * （含 liftAboveRecent 让位）；非 null = 记忆位（渲染时仍恒钳制） */
export const approvalBadgePos = ref<BadgePos | null>(loadBadgePos())

/** 拖动落定写入：先推进 ref（在场色点即帧跟手态已一致）再经 safeStorage 落盘
 * ——健壮性红线禁裸 localStorage：pointerup 事件链内裸写抛错会打断同事件
 * 其余处理器，隐私模式属性访问即抛（useAgentTerminalFloat 同注记在案）；
 * 超额/不可用时静默降级为会话内生效 */
export function saveBadgePos(p: BadgePos): void {
  const clamped = clampBadgePos(p)
  approvalBadgePos.value = clamped
  safeStorage.setItem(APPROVAL_BADGE_POS_KEY, JSON.stringify(clamped))
}

/** 复位（设置→通用入口）：清盘 + 推进 ref（在场色点立即回默认锚点） */
export function clearBadgePos(): void {
  approvalBadgePos.value = null
  safeStorage.removeItem(APPROVAL_BADGE_POS_KEY)
}
