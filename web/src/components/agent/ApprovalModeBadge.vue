<script setup lang="ts">
/**
 * 全局放行常驻徽标（P-20261002-126 + P-20261003-316 三档化）：审批档位为任一
 * 放行档（会话级 / 24h / 永久）期间，悬浮于右下角审批卡堆同锚点（全路由可见）
 * ——「高危操作正在被静默放行」这一安全面必须常驻可见，不能只在不弹卡的缺席里
 * 被动感知。按档分语：永久「全局放行中」/ 24h 带剩余时限（分钟粒度自走）/
 * 会话级带放行会话数。
 * 收起形态（P-20261203-1）：胶囊右端悬显「×」，点击缩为仅脉冲色点（12px 视觉
 * 点 + 24px 最小命中区），点击色点恢复完整胶囊——「常驻可见」收窄为「在场可
 * 发现 + hover 可读（title）+ 点击可管理」，只去掉完整胶囊 17h 常驻的过强呈现。
 * 刻意不设「完全隐藏」档：那会精确复刻 P-126 立案动机的失败态（恢复入口全靠
 * 想起设置页）；收起态是会话级 ref 不持久化——整页刷新/实例重开恢复完整胶囊
 * （SPA 路由切换不 remount——本组件挂 App.vue router-view 外，收起态跨路由
 * 保持），且档位退场后再进（到期/手动恢复询问后又重新放行）时重置回完整形态，
 * 新一轮放行决策重新完整提醒。
 * 色点拖动（P-20261203-2）：收起色点可拖动自选摆放防遮挡重要内容——5px 阈值
 * 判点击/拖动（<阈值仍是点击恢复，≥阈值拖动、松手才落盘），位置设备本地记忆
 * （sc.approvalBadge.pos 经 utils/approvalBadgePos，收起渲染恒钳制视口内）；
 * 完整胶囊不拖（保护其点击=直达设置语义）。复位入口在设置→通用档位下拉旁
 * （双击复位与点击恢复同元素互斥，评审 M1 改设置页动作）。
 * 结构（P-20261203-1 评审 A2）：外层 span 只做 fixed 定位 + 胶囊描边，胶囊主体
 * button（直达设置）与「×」收起钮为兄弟双 button——× 若内嵌主体 button 构成
 * button-in-button（无效 HTML + 可达性破坏）。既有 e2e 锚
 * data-test="aprv-allow-badge" 随胶囊主体 button 原位保留（title/文案/点击
 * 直达语义不动，approve-all-confirm.spec 点击直达链零回归）。
 * 层级刻意低于 modal（1500）：放行是指示不是闸门，不得遮挡/挡点设置弹层
 * 等浮层（否则点击徽标打开的恢复入口自身会被徽标挡住保存钮）；审批卡
 * （.agent-input-stack，z 3000）在场时徽标让位于卡片，裁决面优先。P-226 起
 * 卡堆无卡时也常驻「最近裁决」触发条占住本角——该形态下让位方向反转，徽标
 * 上抬到触发条上方（liftAboveRecent），收起色点形态同锚点上抬（遮挡面只缩
 * 不增），常驻可见性与恢复入口不缩水。
 * 悬停说明全局语义（native title，与审批卡按钮同口径）；点击直达恢复入口
 * （设置 → 通用 → 高危操作审批档位下拉，经 OPEN_SETTINGS_EVENT 既有通道，
 * show 由宿主 Layout/HomeView 监听同一事件置位）。大屏路由（/monitor）无
 * 设置弹窗宿主，先路由回首页待监听挂载后再发定位事件。
 * 档位镜像来源：approvals store（mode/expiresAt/sessionCount——启动首查 +
 * settings.changed 广播跟随 + 档位裁决同帧镜像），本组件除收起 ref 外零独立
 * 状态；24h 到期由分钟自走钟检测，到点即拉 refreshMode（服务端 10min 巡检
 * 物化兜底）。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from '../../composables/useI18n'
import { useApprovalsStore } from '../../stores/approvals'
import { clampBadgePos, saveBadgePos, approvalBadgePos, type BadgePos } from '../../utils/approvalBadgePos'
import { openSettingsTab } from '../../utils/openSettings'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const approvals = useApprovalsStore()

const allowActive = computed(() => approvals.allowActive)

// P-226 让位反转（无卡形态）：卡堆无 pending 卡但「最近裁决」触发条常驻本角
// 时（近期有过终态审批的活跃实例近乎恒在），徽标上抬到触发条上方——放行态
// 安全指示与设置恢复入口不得被常驻元素挡死（pending 卡在场仍是徽标让位卡片
// 的既有语义，临时遮挡可接受）。上抬量 = 触发条高 ~28px + 卡堆 gap 8px
// （ApprovalCards 触发条样式若调整需同步此值）；大屏路由卡堆整体让位（不出
// 触发条），无需上抬。收起色点形态同样吃此上抬（class 落在外层锚点 span）
const liftAboveRecent = computed(() =>
  approvals.pendingCount === 0 && approvals.recent.length > 0 && route.name !== 'monitor')

// 收起形态（P-20261203-1）：会话级 ref，不持久化（对比 ApprovalCards 的
// RECENT_DISMISS_KEY localStorage 先例——那是裁决回看条的非安全指示器；安全
// 指示器的收起必须刷新即回完整形态）。watch 在档位退场时重置：重新放行是
// 新一轮决策，完整胶囊提醒重新在场
const collapsed = ref(false)
watch(allowActive, (active) => {
  if (!active) collapsed.value = false
})

/** 24h 剩余时限（分钟粒度）：expiresAt 由 store 镜像，nowMin 自走钟驱动重算；
 *  已到点（≤0）显示「即将恢复询问」弱化态（refreshMode 纠正档位后的下一帧
 *  徽标整体退场） */
const nowMin = ref(Date.now())
let ticker: ReturnType<typeof setInterval> | null = null
onMounted(() => {
  ticker = setInterval(() => {
    nowMin.value = Date.now()
    // 到点即拉一次镜像（服务端巡检物化最迟 10min 后到，徽标不显陈旧放行态）
    if (approvals.mode === 'allow-24h' && remainingMs.value <= 0) void approvals.refreshMode()
  }, 30_000)
})
onBeforeUnmount(() => {
  if (ticker) clearInterval(ticker)
})

const remainingMs = computed(() => {
  if (!approvals.expiresAt) return 0
  return new Date(approvals.expiresAt).getTime() - nowMin.value
})

/** 剩余文案：≥1h 显「Xh Ym」，否则「Ym」；插值走命名参数（vue-i18n 纪律） */
const remainingText = computed(() => {
  const ms = remainingMs.value
  if (ms <= 0) return ''
  const totalMin = Math.ceil(ms / 60_000)
  const h = Math.floor(totalMin / 60)
  const m = totalMin % 60
  return h > 0 ? t('approval.badge.remainingHM', { h, m }) : t('approval.badge.remainingM', { m })
})

/** 徽标文案（按档分语） */
const badgeText = computed(() => {
  if (approvals.mode === 'allow-24h') {
    return remainingText.value
      ? t('approval.badge.h24', { remaining: remainingText.value })
      : t('approval.badge.h24Ending')
  }
  if (approvals.mode === 'allow-session') {
    return t('approval.badge.session', { n: approvals.sessionCount })
  }
  return t('approval.badge.always')
})

/** 悬停说明（按档分语，恢复入口指引同原） */
const badgeTip = computed(() => {
  if (approvals.mode === 'allow-24h') return t('approval.badge.tip24h')
  if (approvals.mode === 'allow-session') return t('approval.badge.tipSession')
  return t('approval.badge.tipAlways')
})

/** 收起色点悬停说明（评审 A3：仅 title 不做 hover 展开预览——预览态与常态
 *  视觉全同但点击语义不同的二义不引入）= 按档全局语义 + 恢复/拖动指引 */
const collapsedTip = computed(() => `${badgeTip.value} ${t('approval.badge.collapsedTip')}`)

// ============== 收起色点拖动（P-20261203-2）==============
// 拖动仅限收起色点（完整胶囊不拖——保护其点击=直达设置语义，避免胶囊上
// 点击/拖动阈值误触）。交互面与悬浮球（AgentTerminalMini）同构：5px 阈值
// 判距（<阈值=点击恢复胶囊、≥阈值=拖动），pointerup 松手才落盘。
// 位置记忆走 utils/approvalBadgePos 模块级 ref（设备本地 sc.approvalBadge.pos，
// 设置→通用「复位色点位置」清——同一 ref 复位即时反映到在场色点）。
const DRAG_THRESHOLD = 5
const dotDragging = ref(false) // 拖动进行中：半透明反馈，避开「遮挡落点」
let dotDragStart = { mx: 0, my: 0, x: 0, y: 0 }
let dotMoved = false
// 拖动后的合成 click 不触发「点击恢复」：click 在 pointerup 同序列派发，
// 守卫须跨过该派发再清（宏任务 clearTimeout 时点晚于 click）
let dotClickGuard = false

function detachDotDragListeners(): void {
  window.removeEventListener('pointermove', onDotPointerMove)
  window.removeEventListener('pointerup', onDotPointerUp)
  window.removeEventListener('pointercancel', onDotPointerCancel)
}

function onDotPointerDown(e: PointerEvent) {
  if (e.button !== 0) return
  // 拖动起点取色点钮当前渲染位（默认锚点形态下 ref 为 null，rect 即真位）
  const rect = (e.currentTarget as HTMLElement).getBoundingClientRect()
  dotDragStart = { mx: e.clientX, my: e.clientY, x: rect.left, y: rect.top }
  dotMoved = false
  dotDragging.value = false
  window.addEventListener('pointermove', onDotPointerMove)
  window.addEventListener('pointerup', onDotPointerUp)
  window.addEventListener('pointercancel', onDotPointerCancel)
}

function onDotPointerMove(e: PointerEvent) {
  const dx = e.clientX - dotDragStart.mx
  const dy = e.clientY - dotDragStart.my
  if (!dotMoved && Math.hypot(dx, dy) < DRAG_THRESHOLD) return
  dotMoved = true
  dotDragging.value = true
  approvalBadgePos.value = clampBadgePos({ x: dotDragStart.x + dx, y: dotDragStart.y + dy })
}

function onDotPointerUp() {
  detachDotDragListeners()
  dotDragging.value = false
  if (!dotMoved) return
  const p = approvalBadgePos.value as BadgePos
  saveBadgePos(p)
  dotClickGuard = true
  setTimeout(() => { dotClickGuard = false }, 0)
}

function onDotPointerCancel() {
  // pointercancel（浏览器手势接管等）：摘监听防 window 泄漏。已发生的位移
  // 保持现状并照常落盘——画面已落位，不落盘会造成记忆位与所见不一致
  detachDotDragListeners()
  dotDragging.value = false
  if (dotMoved) {
    const p = approvalBadgePos.value as BadgePos
    saveBadgePos(p)
    dotClickGuard = true
    setTimeout(() => { dotClickGuard = false }, 0)
  }
}

// 宿主卸载兜底摘除 window 级监听（拖动进行中销毁的场景，悬浮球 dispose 先例）
onBeforeUnmount(detachDotDragListeners)

/** 记忆位渲染：收起态且有记忆位时锚点改 left/top 定位（默认右下锚点让位）；
 *  渲染恒钳制——窗口 resize 后记忆位出界的廉价自愈（评审 S-3），无需监听器 */
const dotAnchorStyle = computed(() => {
  if (!collapsed.value || !approvalBadgePos.value) return undefined
  const p = clampBadgePos(approvalBadgePos.value)
  return { left: `${p.x}px`, top: `${p.y}px`, right: 'auto', bottom: 'auto' }
})

function onDotClick(): void {
  if (dotClickGuard) return
  collapsed.value = false
}

/** 恢复入口：设置弹窗定位「通用」分区。大屏路由先回首页——OPEN_SETTINGS_EVENT
 * 的 show 宿主监听（useHomeGlobalListeners）随 HomeView 挂载注册，nextTick
 * 冲刷后再发事件，直达不落空 */
async function openRecovery(): Promise<void> {
  if (route.name === 'monitor') {
    await router.push({ name: 'home' })
    await nextTick()
  }
  openSettingsTab('general')
}
</script>

<template>
  <span
    v-if="allowActive"
    class="aprv-allow-anchor"
    :class="{
      'aprv-allow-anchor--pill': !collapsed,
      'aprv-allow-anchor--lifted': liftAboveRecent,
    }"
    :style="dotAnchorStyle"
  >
    <template v-if="!collapsed">
      <button
        type="button"
        class="aprv-allow-badge"
        data-test="aprv-allow-badge"
        :title="badgeTip"
        :aria-label="badgeTip"
        @click="openRecovery"
      >
        <span class="aprv-allow-dot" />
        {{ badgeText }}
      </button>
      <button
        type="button"
        class="aprv-allow-collapse"
        data-test="aprv-allow-badge-collapse"
        :title="t('approval.badge.collapseTip')"
        :aria-label="t('approval.badge.collapseTip')"
        @click="collapsed = true"
      >
        <span
          class="aprv-allow-collapse-x"
          aria-hidden="true"
        >×</span>
      </button>
    </template>
    <button
      v-else
      type="button"
      class="aprv-allow-dotbtn"
      :class="{ 'aprv-allow-dotbtn--drag': dotDragging }"
      data-test="aprv-allow-badge-dot"
      :title="collapsedTip"
      :aria-label="collapsedTip"
      @pointerdown="onDotPointerDown"
      @click="onDotClick"
    >
      <span class="aprv-allow-dot aprv-allow-dot--lg" />
    </button>
  </span>
</template>

<style scoped>
/* 独立 fixed 锚点与审批卡堆同角（bottom 76 清开底部工具条）；z 1500 刻意
   低于 modal（~2000+）高于页面内容——指示让位浮层，见组件头注释。
   胶囊描边/底色落在外层锚点 span（双 button 兄弟结构的胶囊外观载体），
   收起色点形态（--pill 缺席）退成裸脉冲点 */
.aprv-allow-anchor {
  position: fixed; right: 16px; bottom: 76px; z-index: 1500;
  display: inline-flex; align-items: center; font-size: 0.72em;
}
.aprv-allow-anchor--pill {
  border: 1px solid var(--status-waiting); border-radius: 999px;
  background: var(--bg-panel); box-shadow: var(--shadow-pop-sm);
}
.aprv-allow-anchor--pill:hover { filter: brightness(1.1); }
/* 无卡仅「最近裁决」触发条形态的上抬位（liftAboveRecent）：底距 = 原位 76px
   + 触发条高 ~28px + 卡堆 gap 8px——ApprovalCards 触发条样式若调整需同步 */
.aprv-allow-anchor--lifted { bottom: 112px; }
/* form 控件不吃祖先 font-size 继承（UA 默认 13.33px 会撑大胶囊 ~40%）——
   三钮显式回 inherit，字号统一由锚点 0.72em 单点定义（基线胶囊字号口径） */
.aprv-allow-badge, .aprv-allow-collapse, .aprv-allow-dotbtn { font-size: inherit; }
.aprv-allow-badge {
  display: inline-flex; align-items: center; gap: 6px;
  border: none; border-radius: 999px; background: transparent;
  color: var(--text-primary); line-height: 1.4; padding: 3px 4px 3px 10px;
  cursor: pointer;
}
.aprv-allow-collapse {
  /* 悬显（评审 A3）：hover/focus 才现形，非常驻防视觉噪音；透明占位避免
     hover 时布局抖动；align-self 拉满胶囊高保证 ~20px 纵向命中区 */
  align-self: stretch; display: inline-flex; align-items: center;
  border: none; background: transparent; padding: 0 8px 0 0;
  color: var(--text-secondary); cursor: pointer; border-radius: 999px;
  opacity: 0; transition: opacity var(--motion-base) ease;
}
.aprv-allow-anchor:hover .aprv-allow-collapse,
.aprv-allow-collapse:focus-visible { opacity: 1; }
.aprv-allow-collapse:hover { color: var(--text-primary); }
.aprv-allow-collapse-x { font-size: 1.15em; line-height: 1; }
/* 收起态色点钮（P-20261203-1 评审 A4）：12px 视觉点 + 24px 最小可点目标
   （不可见命中区靠按钮本体尺寸），键盘可聚焦可达；拖动面（P-20261203-2
   评审 S-1）touch-action:none 统一触屏 pointer 手势（防浏览器滚动/手势接管
   打断拖动）+ user-select:none 防拖动触发文本选择——悬浮球先例缺
   touch-action 属潜在缺口，新代码不复制 */
.aprv-allow-dotbtn {
  width: 24px; height: 24px; display: inline-flex; align-items: center;
  justify-content: center; border: none; background: transparent;
  padding: 0; cursor: pointer; border-radius: 50%;
  touch-action: none; user-select: none;
}
/* 拖动进行中反馈（悬浮球 is-dragging 同款半透明）：避开「遮挡落点」 */
.aprv-allow-dotbtn--drag { opacity: 0.5; cursor: grabbing; }
.aprv-allow-dot {
  width: 6px; height: 6px; border-radius: 50%;
  background: var(--status-waiting);
  animation: aprv-allow-pulse 1.2s ease-in-out infinite;
}
.aprv-allow-dot--lg { width: 12px; height: 12px; }
@keyframes aprv-allow-pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.35; }
}
@media (prefers-reduced-motion: reduce) {
  .aprv-allow-dot { animation: none; }
}
</style>
