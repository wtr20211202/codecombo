<script setup lang="ts">
import { ref } from 'vue'
import FileTreeView from '../../views/files/FileTreeView.vue'
import { safeAsync } from '../../utils/async-component'
const CommitPanel = safeAsync(() => import('../../views/git/CommitPanel.vue'))
const TodoPanel = safeAsync(() => import('../../views/todos/TodoPanel.vue'))
// 笔记面板已迁出侧栏（P-20261108-2）：成主区/首页独立视图 NotesView，勿在此回挂
//（单例引擎下双宿主 = 同屏两份面板互抢事件）
const ChangeStreamPanel = safeAsync(() => import('../../views/stream/ChangeStreamPanel.vue'))
const EnvProfilePanel = safeAsync(() => import('../../views/env/EnvProfilePanel.vue'))
const SyncCenterPanel = safeAsync(() => import('../../views/sync/SyncCenterPanel.vue'))
import { useI18n } from '../../composables/useI18n'
import { useNarrowLayout } from '../../composables/useNarrowLayout'
import { useLayoutLockStore } from '../../stores/layoutLock'
import type { SideView } from '../../composables/usePanelLayout'

const props = defineProps<{
  sideView: SideView
  showSidePanel: boolean
  sidePanelWidth: number
  fontSize: number
  commitLocation: 'sidebar' | 'bottom'
}>()

// safeAsync 组件手动重试：递增后作为 :key 触发重新挂载（重新执行 loader）
const asyncRetryTick = ref(0)

const emit = defineEmits<{
  'update:sidePanelWidth': [width: number]
  fileClick: [file: { path: string; name: string }]
  openInTerminal: [dirPath: string]
  openDiff: [params: { path: string; name: string; oldRef: string; newRef?: string }]
  compareBaseline: [file: { path: string; name: string }]
  /** 目录右键「在此目录搜索」（P-20261003-118）：宿主开搜索面板并预填目录 glob */
  searchInDir: [relDir: string]
  /** 文件树右键「在分屏打开」（P-20261003-321）：宿主走 openInSplitByPath 既有链路
   *  （载荷与 tab 右键同形：路径字符串） */
  openInSplit: [path: string]
  /** 窄屏抽屉遮罩点击关闭（P-20261019-7）：桌面形态不触发 */
  close: []
}>()

const { t } = useI18n()
const { narrow } = useNarrowLayout()
const fileTreeRef = ref<InstanceType<typeof FileTreeView> | null>(null)

defineExpose({ fileTreeRef })

// 拖拽调整左侧面板宽度（内置在组件内部）。Pointer Events + 指针捕获
// （P-20261204-2，自 mouse 事件族迁移——行为等价超集）：mouse 族在窗外释放/
// 快速拖动/触屏手势接管时丢 move/up 必粘滞（resizingSide 光标与 userSelect
// 残留，全页无法选文本），capture + pointercancel + window blur 三路兜底统一
// teardown；capture 后事件仍沿祖先链冒泡至 document，监听挂点保持 document 级
// 不改绑把手元素（对 capture 中途丢失也更健壮）。钳制边界经 atClampEdge 渲染
// not-allowed 光标（消除「零位移零反馈」的拖不动错觉）
const SIDE_MIN = 180
const SIDE_MAX = 500
const resizingSide = ref(false)
const atClampEdge = ref<'none' | 'min' | 'max'>('none')
function startSideResize(e: PointerEvent) {
  // 布局锁定（P-20261003-180）：拖拽类交互统一短路，点击/键盘不受影响
  if (useLayoutLockStore().interceptDrag(e)) return
  e.preventDefault()
  resizingSide.value = true
  const root = document.querySelector('.ide-root')
  if (root) root.classList.add('resizing')
  // 拖宽侧栏后指针会落到文件树条目（draggable）上，浏览器会发起原生 HTML5
  // 拖拽劫持鼠标（move/up 停发）导致拖宽卡死——拖拽期间统一抑制
  const suppressDrag = (ev: Event) => ev.preventDefault()
  document.addEventListener('dragstart', suppressDrag, true)
  document.body.style.userSelect = 'none'
  const startX = e.clientX
  const startWidth = props.sidePanelWidth
  // 指针捕获（失败不阻断：pointerId 失活抛 NotFoundError、环境缺 API 抛
  // TypeError——document 级监听仍兜底）；blur 兜底路径没有 pointerup，捕获
  // 不隐式释放，残留会把后续指针事件重定向到把手，teardown 显式释放
  const handle = e.currentTarget as Element | null
  let captured: { el: Element; pointerId: number } | null = null
  try {
    if (handle) {
      handle.setPointerCapture(e.pointerId)
      captured = { el: handle, pointerId: e.pointerId }
    }
  } catch { /* silent-by-design: 捕获不可用时靠 document 级监听兜底，拖拽不受影响 */ }
  function onMove(ev: PointerEvent) {
    if (!resizingSide.value) return
    const raw = startWidth + (ev.clientX - startX)
    atClampEdge.value = raw < SIDE_MIN ? 'min' : raw > SIDE_MAX ? 'max' : 'none'
    emit('update:sidePanelWidth', Math.max(SIDE_MIN, Math.min(SIDE_MAX, raw)))
  }
  // pointerup / pointercancel（触屏手势接管）/ window blur（Alt-Tab）统一
  // 收口：三条路径都绝不再残留拖拽态（幂等——重复触发各步均为无害空操作）
  function onUp() {
    resizingSide.value = false
    atClampEdge.value = 'none'
    if (root) root.classList.remove('resizing')
    document.removeEventListener('dragstart', suppressDrag, true)
    document.body.style.userSelect = ''
    if (captured) {
      try { captured.el.releasePointerCapture(captured.pointerId) } catch { /* 已隐式释放/pointerId 失活——忽略 */ }
      captured = null
    }
    document.removeEventListener('pointermove', onMove)
    document.removeEventListener('pointerup', onUp)
    document.removeEventListener('pointercancel', onUp)
    window.removeEventListener('blur', onUp)
  }
  document.addEventListener('pointermove', onMove)
  document.addEventListener('pointerup', onUp)
  document.addEventListener('pointercancel', onUp)
  window.addEventListener('blur', onUp)
}
</script>

<template>
  <!-- 窄屏抽屉遮罩（P-20261019-7）：侧栏在 ≤700px 是覆盖主区的 drawer，
       点遮罩即收起；桌面形态不渲染 -->
  <Transition name="side-mask">
    <div
      v-if="narrow && showSidePanel"
      class="ide-side-mask"
      data-testid="side-drawer-mask"
      @click="emit('close')"
    />
  </Transition>
  <div
    v-show="showSidePanel"
    id="side-panel"
    :class="['ide-side-panel', { 'is-drawer': narrow }]"
    data-testid="side-panel"
    role="region"
    :aria-label="t('layout.sidebar')"
    :style="{ width: sidePanelWidth + 'px', fontSize: fontSize + 'px' }"
  >
    <!-- TODO 面板（P-20261002-25）：代码注释标记聚合；自管刷新，无对外事件。
         置于 files 分支前：历史 commitLocation!=='sidebar' 兜底不得遮蔽本视图 -->
    <TodoPanel
      v-if="sideView === 'todos'"
      :key="'sp-todo-' + asyncRetryTick"
      @retry="asyncRetryTick++"
    />
    <!-- 跨项目变更流面板（P-20261003-232）：file.changed 跨项目聚合时间线，
         自管轮询（挂载启动/卸载停表），无对外事件 -->
    <ChangeStreamPanel
      v-else-if="sideView === 'stream'"
      :key="'sp-stream-' + asyncRetryTick"
      @retry="asyncRetryTick++"
    />
    <!-- 项目环境画像面板（P-20261007-14）：dev 端口观测 × 哨兵规则 × 部署目标
         摘要一页简历，跟随当前项目自管加载，无对外事件 -->
    <EnvProfilePanel
      v-else-if="sideView === 'env'"
      :key="'sp-env-' + asyncRetryTick"
      @retry="asyncRetryTick++"
    />
    <!-- 多实例同步中心（P-20261023-1）：项目+上下文跨实例拉取/推送，自管
         取数与进度（WS 广播 + 轮询兜底），无对外事件 -->
    <SyncCenterPanel
      v-else-if="sideView === 'sync'"
      :key="'sp-sync-' + asyncRetryTick"
      @retry="asyncRetryTick++"
    />
    <FileTreeView
      v-else-if="sideView === 'files' || commitLocation !== 'sidebar'"
      ref="fileTreeRef"
      @file-click="emit('fileClick', $event)"
      @open-in-terminal="emit('openInTerminal', $event)"
      @compare-baseline="emit('compareBaseline', $event)"
      @search-in-dir="emit('searchInDir', $event)"
      @open-in-split="emit('openInSplit', $event)"
    />
    <CommitPanel
      v-else
      :key="'sp-commit-' + asyncRetryTick"
      @retry="asyncRetryTick++"
      @open-diff="emit('openDiff', $event)"
    />
  </div>
  <div
    v-show="showSidePanel"
    class="ide-side-resizer"
    :class="{ 'is-resizing': resizingSide, 'at-clamp-edge': atClampEdge !== 'none' }"
    @pointerdown="startSideResize"
  />
</template>

<style scoped>
.ide-side-panel {
  background: var(--bg-primary);
  border-right: 1px solid var(--border-default);
  overflow: hidden;
  flex-shrink: 0;
  /* 拖拽时禁止内容选择 */
  user-select: none;
}

/* 窄屏抽屉遮罩：位于侧栏之下（侧栏 z-index 900）、内容区之上；上下让出
   顶栏与 52px 底部切换器——drawer 打开时仍可直接点底栏切到终端/再点文件
   收起（全屏遮罩会把切换器一起挡住，实测等于逼用户先找遮罩边缘） */
.ide-side-mask {
  position: fixed;
  left: 0;
  right: 0;
  top: var(--topbar-height, 40px);
  bottom: var(--narrow-rail-height, 52px);
  z-index: 890;
  background: var(--overlay-mask);
}
.side-mask-enter-active,
.side-mask-leave-active { transition: opacity var(--motion-base) var(--ease-standard); }
.side-mask-enter-from,
.side-mask-leave-to { opacity: 0; }

/* 侧栏宽度拖拽把手：命中区 8px + 常显竖向握把纹（纯透明把手等于不存在），
   悬停/拖拽中握把与底色高亮。命中区内收贴面板侧（P-20261204-2 S2③，与
   SidebarResizer 族的 P-20261111-7 几何镜像：margin-left:-8px 右溢 0）——
   旧实现整带落在分界线主区侧 [线, 线+8]、握把纹悬在 ≈线+4，对准分界线抓取
   常落空；内收后带为 [线-8, 线]，点分界线即命中，主区侧零重叠（不重演
   P-20261111-7 的选区截胡）。吃的是 .tree-item 12px 内边距不触文本。 */
.ide-side-resizer {
  width: 8px;
  margin-left: -8px;
  cursor: col-resize;
  background: transparent;
  flex-shrink: 0;
  position: relative;
  transition: background var(--motion-base);
  /* 触屏手势接管防御（P-20261204-2）：竖向把手落 pointerdown 后浏览器可能
     判定滚动/长按手势发起 pointercancel——把手带内手势归拖拽 */
  touch-action: none;
}
.ide-side-resizer::after {
  content: '';
  position: absolute;
  top: 0;
  bottom: 0;
  /* 握把纹贴命中区右缘 = 侧栏分界线（内收后盒中线已不落在分界线上） */
  right: 0;
  width: 2px;
  border-radius: 1px;
  background: var(--border-default);
  opacity: 0.6;
  transition: background var(--motion-base), opacity var(--motion-base);
}
.ide-side-resizer:hover,
.ide-side-resizer.is-resizing {
  background: color-mix(in srgb, var(--accent-blue) 14%, transparent);
}
/* 钳制边界反馈（P-20261204-2 S2①）：请求宽已越 180/500 且拖动方向同侧——
   not-allowed 取代 col-resize（capture 中光标随捕获元素），消除「零位移
   零反馈」的拖不动错觉 */
.ide-side-resizer.at-clamp-edge {
  cursor: not-allowed;
}
.ide-side-resizer:hover::after,
.ide-side-resizer.is-resizing::after {
  background: var(--accent-blue);
  opacity: 1;
}
</style>
