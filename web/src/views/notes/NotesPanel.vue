<script setup lang="ts">
// 笔记面板（P-20261002-110 单篇便签 → P-20261107-2 多篇笔记库 → P-20261107-5
// 独立化 → P-20261108-2 独立视图 → P-20261108-3 单库化）：快捷新建 + 管理侧栏 +
// markdown 编辑/预览双栏 + 续迁横幅。笔记只有项目无关的一个库（/api/notes 族，
// 「全局库|项目库」双源切换退役），项目归属靠标题「[项目名] 」前缀——侧栏标题
// 搜索即按项目筛。数据面收在 useNotesMulti 单例引擎，本组件只做呈现与事件接线。
// 宿主 = NotesView（项目页主区 / 首页 overlay 两形态，closable 时头部出关闭钮，
// 关闭语义归宿主）。
//
// 快捷键（keymap notes 域，useNotesKeyboard 焦点域消费——按面板根 contains 判定，
// 宿主无关）：保存（未命名且有内容时顺带命名——notepad「保存即命名」心智，取消
// 即本会话不再追问）/新建（命名后置：空标题建篇即激活进编辑，「无标题笔记」占位）/
// 重命名/笔记 tab 键盘循环（P-20261112-9-S2）。页签双击 = 重命名（与容器空白区
// 双击新建 P-20261112-8 分层）。
//
// 兼容端点协议保持：notes-editor/notes-preview/notes-mode-*/notes-status 等
// data-testid 与单文档时代一致（e2e 既有契约面）。
// 覆盖保护三件套：自动保存默认带 baseUpdatedAt，409 挂起冲突条三动作
// （用我的覆盖/载入服务端版本/另存为新篇）；丢失上界 = 防抖窗（诚实声明，
// beforeunload keepalive fetch 尽力而为）。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { NButton, NEmpty, NIcon, NSpin } from 'naive-ui'
import { CloseOutline } from '@vicons/ionicons5'
import { getUnlockToken } from '../../stores/lock'
import { GLOBAL_NOTES_SCOPE } from '../../api/client'
import { useI18n } from '../../composables/useI18n'
import { promptDialog } from '../../composables/useDialog'
import { useOpsChannelState } from '../../composables/useOpsChannel'
import { useNotesKeyboard } from '../../composables/useNotesKeyboard'
import { useNotesPanelPresentation } from '../../composables/useNotesPanelPresentation'
import { displayNoteTitle, suggestNoteTitle } from '../../utils/noteTitle'
import { computeAnchoredSelection } from '../../utils/notesExternalSync'
import {
  NOTES_EXTERNAL_UPDATE, NOTES_ORIGIN_HEADER, notesOriginNonce, notesSaveUrl,
  useNotesMulti, type NotesEditorSnapshot,
} from '../../composables/useNotesMulti'
import { OPS_NOTES_UPDATED, type NotesExternalUpdateDetail } from '../../utils/opsEvents'
import SidebarResizer from '../../components/common/SidebarResizer.vue'
import NotesMigrationBanner from './NotesMigrationBanner.vue'
import NotesPanelHeader from './NotesPanelHeader.vue'
import NotesPreviewPane from './NotesPreviewPane.vue'
import NotesSidebar from './NotesSidebar.vue'
import NotesTagsRow from './NotesTagsRow.vue'

defineProps<{
  /** 宿主提供关闭语义（NotesView 两形态）：头部出关闭钮，点击抛 close */
  closable?: boolean
}>()
const emit = defineEmits<{ (e: 'close'): void }>()

const { t } = useI18n()

// 单例引擎（单库：全部读写走 /api/notes 族，无作用域切换）
const notes = useNotesMulti()

// edit | preview——切换不重置编辑态，仅换呈现层
// 管理侧栏（列表/搜索/回收站，子组件 NotesSidebar）显隐——独立视图大区域默认常显
// （P-20261108-2，notepad 文档列表心智）；窄屏（≤700px）放不下列表+编辑面默认收起。
// 两态随 uiState notesView 呈现态子字段持久化（P-20261112-6-S3）：跨刷新/跨宿主
// 切换一致恢复（窄屏 sidebarOpen 恢复让位出厂收起），读写与竞态守卫收口在
// useNotesPanelPresentation
const { mode, sidebarOpen, restorePresentation } = useNotesPanelPresentation()

// 侧栏宽度可调（P-20261112-9 S1）：180-400px 拖拽 + localStorage 记忆
// （sc.notes.sidebarWidth，键名约定 sc.<panel>.sidebarWidth 同 agentTerminal/
// remoteConsole 先例——不进 uiState 键族）；拖拽/记忆/键盘微调/双击复位全在
// SidebarResizer（useSidebarWidth）内，本面板只持值。默认宽 220→260：「[项目名]
// 交接」前缀标题少截断（远程主机列表同款痛点先例）；无存量记忆值（新键），
// 不涉及迁移。窄屏默认收起不受影响（侧栏与把手同随 sidebarOpen 不挂载）
const NOTES_SIDEBAR_W_MIN = 180
const NOTES_SIDEBAR_W_MAX = 400
const NOTES_SIDEBAR_W_DEFAULT = 260
const notesSidebarWidth = ref(NOTES_SIDEBAR_W_DEFAULT)

const panelRoot = ref<HTMLElement | null>(null)
const editorRef = ref<HTMLTextAreaElement | null>(null)

// 「已保存」闪示（快捷保存的可见反馈——自动保存走既有 dirty/saving 态徽标）
const justSaved = ref(false)
let savedFlashTimer: ReturnType<typeof setTimeout> | null = null
// 本会话内拒绝命名的篇（Ctrl+S 命名追问取消一次即不再问——显式取消是意图）
const namingDeclined = new Set<string>()

const statusText = computed(() => {
  if (justSaved.value) return t('notes.panel.saved')
  return ({
    idle: '',
    dirty: t('notes.panel.dirty'),
    saving: t('notes.panel.saving'),
    error: t('notes.panel.saveFailed'),
  })[notes.activeSaveState.value]
})

/** markdown 预览渲染收口 NotesPreviewPane 子组件（marked+DOMPurify 消毒管线） */

/** tab 条关闭钮：与侧栏行「移入回收站」同动作（软删可恢复） */
function onTrash(id: string): void {
  void notes.trashNote(id)
}

/** 展示标题收口 displayNoteTitle（P-20261210-1）：空标题篇带服务端序号区分 */
function noteTitle(n: { title: string; untitledSeq?: number }): string {
  return displayNoteTitle(n, t)
}

function focusEditor(): void {
  void nextTick(() => editorRef.value?.focus())
}

function flashSaved(): void {
  justSaved.value = true
  if (savedFlashTimer) clearTimeout(savedFlashTimer)
  savedFlashTimer = setTimeout(() => { justSaved.value = false }, 1200)
}

/** 快捷新建：空标题建篇即激活进编辑（命名后置——侧栏「+」/头部「+」/快捷键
 *  三入口同此链），焦点落编辑面立即可打字 */
async function createNoteAndFocus(): Promise<void> {
  const created = await notes.createNote('')
  if (created) focusEditor()
}

/** tab 条空白区双击新建（P-20261112-8，Notepad++/浏览器标签条同款心智）：
 *  dblclick 只认容器本体空白面（target === currentTarget）；页签本体上的双击
 *  是页签自己的重命名（P-20261112-9-S2），容器守卫只认空白面，两链分层互不波及 */
function onTabsDblclick(e: MouseEvent): void {
  if (e.target !== e.currentTarget) return
  void createNoteAndFocus()
}

/** 标签行 add/remove（P-20261112-7 S2）：NotesTagsRow 纯呈现，增删在此转
 *  引擎 editTags（全量数组）——归一化/去重短路/防抖保存/409 冲突链全在
 *  引擎内，与内容编辑同窗合并一次 PUT */
function onTagAdd(tag: string): void {
  const id = notes.activeId.value
  if (!id) return
  notes.editTags(id, [...notes.activeTags.value, tag])
}
function onTagRemove(tag: string): void {
  const id = notes.activeId.value
  if (!id) return
  notes.editTags(id, notes.activeTags.value.filter(x => x !== tag))
}

/** chip 点击按标签过滤（P-20261112-7 S3，与侧栏徽记同链）：过滤结果清单在
 *  侧栏——窄屏侧栏收起时点 chip 是纯盲操作，顺手展开让反馈可见（桌面侧栏
 *  常开时零行为差异） */
function onTagFilter(tag: string): void {
  void notes.setTagFilter(tag)
  if (!sidebarOpen.value) sidebarOpen.value = true
}

/** 重命名一篇（notesRename 快捷键与头部未来入口缺省当前篇；页签双击显式传
 *  目标篇）：promptDialog 与侧栏行内重命名同款 */
async function renameNote(note?: { id: string; title: string }): Promise<void> {
  const cur = note ?? notes.activeNote.value
  if (!cur) return
  const next = await promptDialog({
    title: t('notes.panel.rename'),
    label: t('notes.panel.renamePrompt'),
    defaultValue: cur.title,
  })
  if (next === null) return
  const ok = await notes.renameNote(cur.id, next.trim())
  if (ok && next.trim()) flashSaved()
}

/** 页签双击重命名（P-20261112-9-S2，侧栏行内重命名按钮的页签对位——tab 条是
 *  高频扫读面；双击前置的两次 click 已 select 本篇，显式传篇消除时序假设） */
function onTabRename(n: { id: string; title: string }): void {
  void renameNote(n)
}

/** 笔记 tab 键盘循环切换（P-20261112-9-S2，notesNextTab/notesPrevTab 消费）：
 *  沿页签条可见序（updatedAt 降序）取模首尾相连；单篇（含空库占位）无可切换
 *  零动作。切篇走引擎 select 同链（内容按需载入），textarea 是 v-show 同一
 *  DOM 节点——焦点留在原处不挪（编辑中连续切篇不丢焦点，notepad 同款心智） */
function cycleTab(delta: 1 | -1): void {
  const list = notes.notes.value
  if (list.length <= 1) return
  const idx = list.findIndex(n => n.id === notes.activeId.value)
  const next = list[(idx < 0 ? 0 : idx + delta + list.length) % list.length]
  if (!next) return
  void notes.select(next.id)
}

/** 快捷保存对 flushSave 的等待封顶（P-20261205-1）：保存车道化后 flushSave 的
 *  promise 在「在途 PUT + trailing 补发」全部收口才 resolve——车道被挂死请求阻塞
 *  （对端无响应，axios 超时 30s）时命名追问不得跟着迟到；renameNote 的 PUT 自带
 *  正文不依赖先行落盘，封顶放行后改名照常排队进车道 */
const FLUSH_WAIT_CAP_MS = 1500

/** 保存当前篇（notesSave 快捷键 + 头部未来入口共用）：先落挂起修改（等待封顶
 *  FLUSH_WAIT_CAP_MS），未命名且有内容时弹命名框（预填正文首行建议——「快捷键保存
 *  命名」；取消 = 本会话不再追问该篇，内容照常已保存）。冲突挂起时跳过命名追问
 *  （冲突条是模态裁决面，不叠第二张弹窗） */
async function saveActiveNote(): Promise<void> {
  const id = notes.activeId.value
  if (!id) return
  await new Promise<void>((resolve) => {
    const settle = () => { clearTimeout(cap); resolve() }
    const cap = setTimeout(settle, FLUSH_WAIT_CAP_MS)
    void notes.flushSave(id).then(settle, settle)
  })
  const meta = notes.activeNote.value
  const content = notes.contents[id] ?? ''
  if (!notes.conflict.value && meta && !meta.title && content.trim() && !namingDeclined.has(id)) {
    const suggested = suggestNoteTitle(content)
    const next = await promptDialog({
      title: t('notes.panel.saveNameTitle'),
      label: t('notes.panel.renamePrompt'),
      defaultValue: suggested,
    })
    if (next === null || !next.trim()) {
      namingDeclined.add(id) // 取消/空名：本会话不再追问（内容已保存，不受影响）
    } else {
      await notes.renameNote(id, next.trim())
    }
  }
  // 反馈门：落盘收口到 idle 才闪「已保存」（error 态不谎报成功；占位空篇没有
  // 「已保存」事实）
  if (notes.saveStates[id] === 'idle' && !notes.isPlaceholder(id)) {
    flashSaved()
  }
  focusEditor()
}

useNotesKeyboard(panelRoot, {
  save: () => { void saveActiveNote() },
  create: () => { void createNoteAndFocus() },
  rename: () => { void renameNote() },
  nextTab: () => { cycleTab(1) },
  prevTab: () => { cycleTab(-1) },
})

/** tab 条右缘溢出渐隐（P-20261112-9-S2 可滚提示）：overflow-x 横滚且右缘外还有
 *  页签时挂 mask 渐隐；滚到最右即摘——提示不撒谎。重算入口：容器 scroll /
 *  自身尺寸变化（ResizeObserver 覆盖侧栏拖宽/窗口缩放）/ 清单面变化（增删篇
 *  与改名都改 scrollWidth；上界 100 篇，派生键拼接零成本） */
const tabsEl = ref<HTMLElement | null>(null)
const tabsFadeRight = ref(false)

function updateTabsFade(): void {
  const el = tabsEl.value
  tabsFadeRight.value = !!el
    && el.scrollWidth > el.clientWidth + 1
    && el.scrollLeft + el.clientWidth < el.scrollWidth - 1
}

watch(tabsEl, (el, _prev, onCleanup) => {
  if (!el) {
    tabsFadeRight.value = false
    return
  }
  // jsdom 无 ResizeObserver（组件直测环境）：跳过尺寸观测，模板上的 scroll
  // 监听仍生效（SessionTimeline 同款 typeof 守卫先例）
  if (typeof ResizeObserver !== 'undefined') {
    const ro = new ResizeObserver(updateTabsFade)
    ro.observe(el)
    onCleanup(() => ro.disconnect())
  }
  updateTabsFade()
})

watch(() => notes.notes.value.map(n => `${n.id}:${n.title}`).join('|'), () => nextTick(updateTabsFade))

/** 管理侧栏展开时拉取软删清单（回收站徽标与恢复/彻底删除动作的数据面）——
 *  immediate：大区域侧栏默认常显，挂载即拉 */
watch(sidebarOpen, (side) => {
  if (side) void notes.loadTrash()
}, { immediate: true })

/** 续迁横幅迁入了旧项目笔记：重拉清单（服务端 notes.updated 广播同样会到，
 *  这里是同窗口确定性收口，不依赖 WS 时序） */
function onMigrated(): void {
  void notes.loadList()
  if (sidebarOpen.value) void notes.loadTrash()
}

/** 换装前 DOM 现场（值 + 选区）：body 未挂载（loading/错误态）时 textarea
 *  不存在，返回 null 免锚定 */
function snapshotEditorSelection(): { value: string; selectionStart: number; selectionEnd: number } | null {
  const el = editorRef.value
  if (!el) return null
  return { value: el.value, selectionStart: el.selectionStart, selectionEnd: el.selectionEnd }
}

// ── 自动合并换装桥（P-20261205-2 S3）：车道内 409 合并没有「面板先快照、再 await
// 引擎」的时点，故引擎回调桥——capture 在写回 contents 前取现场，onMergedWrite 在
// 写回后（Vue 冲刷前的同步窗口）优先 setRangeText 文末追加保撤销栈，nextTick 再按
// 快照偏移恢复选区（合并只在光标之后追加、前缀不变，原偏移成立）。IME 合成期引擎
// 暂缓写回（isComposing=false 才落面），合成结束经 applyHeldAutoMerge 续存
let composing = false

const autoMergeBridge = {
  capture: (noteId: string): NotesEditorSnapshot | null => {
    if (noteId !== notes.activeId.value || mode.value !== 'edit') return null
    return snapshotEditorSelection()
  },
  isComposing: () => composing,
  onMergedWrite: (noteId: string, snap: NotesEditorSnapshot | null, merged: string): void => {
    const el = editorRef.value
    if (!snap || !el || noteId !== notes.activeId.value) return
    // Vue 尚未冲刷（同一任务内）：编辑面值未变时 setRangeText 追加，textarea 撤销
    // 栈保留（浏览器支持不一——抛错/缺方法回落 :value 整值换装，undo 重置为已
    // 声明边界，info 提示可见）
    if (el.value === snap.value && el.value !== merged && typeof el.setRangeText === 'function') {
      try {
        const pos = snap.value.length
        el.setRangeText(merged.slice(pos), pos, pos, 'end')
      } catch { /* silent-by-design: setRangeText 不支持/被禁时降级 :value 换装 */ }
    }
    void nextTick(() => {
      const el2 = editorRef.value
      // 值已再变（合并落面后用户又输入）即让位：偏移恢复只对「合并正文」成立
      if (!el2 || noteId !== notes.activeId.value || el2.value !== merged) return
      const start = Math.min(snap.selectionStart, merged.length)
      const end = Math.min(snap.selectionEnd, merged.length)
      el2.setSelectionRange(start, end)
    })
  },
}

function onCompositionStart(): void {
  composing = true
}

function onCompositionEnd(): void {
  composing = false
  // input 事件先于 compositionend（合成提交文字已进 contents）——此刻续存暂缓合并
  notes.applyHeldAutoMerge()
}

/** 笔记被外部写回（服务端 notes.updated 直通分发 + 前端内部事件统一消费口）。
 *  服务端事件的 projectId = 笔记库哨兵 '_global'，引擎按其对位。
 *  S2 无扰换装（P-20261111-4）：同内容换装已被引擎拦为零触碰；真换装时引擎
 *  返回现场，面板在事件抵达瞬间快照 textarea 值+选区，引擎换值、Vue 写入 DOM
 *  后按新旧内容的前缀/后缀稳定段恢复光标。快照值与换装起点不一致（取数期间
 *  用户又输入/换装的是刚聚焦的另一篇）即放弃锚定——视觉位置交给换装常态 */
async function onExternalUpdate(e: Event): Promise<void> {
  const detail = (e as CustomEvent<NotesExternalUpdateDetail>).detail
  const snap = snapshotEditorSelection()
  const swap = await notes.onExternalUpdate(detail)
  if (!swap || !snap || swap.noteId !== notes.activeId.value || snap.value !== swap.oldContent) return
  await nextTick()
  const el = editorRef.value
  if (!el) return
  const anchored = computeAnchoredSelection(swap.oldContent, swap.newContent, snap.selectionStart, snap.selectionEnd)
  el.setSelectionRange(anchored.selectionStart, anchored.selectionEnd)
}

/** 页面隐藏（切 tab/最小化）：防抖窗内的编辑全部落盘——多端/多标签场景
 *  隐藏面是高频丢失窗。回前台（P-20261205-2 S4 新鲜度自检）：ops 通道无断线
 *  重放（未知 type 直通分发后即丢），冻结/断线期间错过的 notes.updated 不补
 *  送达——回前台主动调引擎 onExternalUpdate（= quiet 清单 + idle 才无扰重读
 *  活动篇），陈旧 idle 页的下一次编辑不再必 409。诚实边界：只保鲜活动篇，
 *  其余已缓存篇仍靠 409+自动合并兜底 */
function onVisibility(): void {
  if (document.visibilityState === 'hidden') {
    void notes.flushAll()
    return
  }
  void notes.onExternalUpdate({ projectId: GLOBAL_NOTES_SCOPE })
}

/** 卸载前的尽力而为：keepalive fetch 直发（uiState 关页补丁同款——sendBeacon
 *  只支持 POST，本族单篇保存只有 PUT 路由；且 sendBeacon 无法携 X-Lock-Token，
 *  锁定实例会被 401 拒收）。携 X-Notes-Origin 与 axios 写路径同口径（S1 回声
 *  抑制——落盘成功的广播按本窗 nonce 跳过；窗即关，主要是协议一致性）。
 *  诚实边界：浏览器不保证送达、>64KB 载荷被浏览器截拒，丢失上界 = 防抖窗 */
function onBeforeUnload(): void {
  for (const id of notes.dirtyIds.value) {
    const content = notes.contents[id] ?? ''
    const base = notes.bases[id]
    // 标签编辑挂起同链携带（与 axios 保存链同口径——tagsDirty 即整体替换，
    // 无挂起不带 tags 不动他窗标签）
    const carryTags = notes.tagsDirty[id] === true
    const body = JSON.stringify({
      content,
      ...(carryTags ? { tags: notes.tags[id] ?? [] } : {}),
      baseUpdatedAt: base || undefined,
    })
    try {
      const headers: Record<string, string> = {
        'Content-Type': 'application/json',
        [NOTES_ORIGIN_HEADER]: notesOriginNonce(),
      }
      const token = getUnlockToken()
      if (token) headers['X-Lock-Token'] = token
      fetch(notesSaveUrl(id), {
        method: 'PUT',
        headers,
        body,
        keepalive: true,
      })
    } catch { /* 尽力而为：失败落回防抖窗丢失上界（诚实声明） */ }
  }
}

// ops 通道重连（connected false→true，P-20261205-2 S4）：断线期间错过的
// notes.updated 不补送达（通道无重放）——重连即回前台同款新鲜度自检（quiet
// 清单 + idle 篇无扰重读）。组件卸载随 setup 作用域自动解绑
const opsState = useOpsChannelState()
watch(opsState.connected, (now, prev) => {
  if (now && prev === false) void notes.onExternalUpdate({ projectId: GLOBAL_NOTES_SCOPE })
})

onMounted(() => {
  window.addEventListener(NOTES_EXTERNAL_UPDATE, onExternalUpdate)
  window.addEventListener(OPS_NOTES_UPDATED, onExternalUpdate)
  document.addEventListener('visibilitychange', onVisibility)
  window.addEventListener('beforeunload', onBeforeUnload)
  notes.setAutoMergeBridge(autoMergeBridge) // 换装桥注册（卸载置空防悬挂 DOM 引用）
  void notes.loadList()
  // 呈现态恢复（P-20261112-6-S3）：与 loadList 活动篇恢复同窗——开态恢复置开 →
  // NotesPanel 懒挂载 → 此处 sidebarOpen/mode 落位（窄屏 sidebarOpen 让位出厂收起）
  void restorePresentation()
})
onBeforeUnmount(() => {
  window.removeEventListener(NOTES_EXTERNAL_UPDATE, onExternalUpdate)
  window.removeEventListener(OPS_NOTES_UPDATED, onExternalUpdate)
  document.removeEventListener('visibilitychange', onVisibility)
  window.removeEventListener('beforeunload', onBeforeUnload)
  // 暂缓合并先续存再落盘（桥先置空——compositionend 不会因卸载而补发，硬退出路径
  // 不续存会把该篇 edit/flushSave 永久门控在 held 态）；flushAll 收口其余挂起篇
  notes.setAutoMergeBridge(null)
  notes.applyHeldAutoMerge()
  if (savedFlashTimer) clearTimeout(savedFlashTimer)
  void notes.flushAll()
})
</script>

<template>
  <div
    ref="panelRoot"
    class="notes-panel"
    data-testid="notes-panel"
  >
    <NotesPanelHeader
      :status-text="statusText"
      :status-kind="notes.activeSaveState.value"
      :sidebar-open="sidebarOpen"
      :mode="mode"
      :closable="closable"
      @create="createNoteAndFocus"
      @toggle-sidebar="sidebarOpen = !sidebarOpen"
      @set-mode="mode = $event"
      @close="emit('close')"
    />
    <!-- 单库化续迁横幅（P-20261108-3）：仍有旧项目笔记滞留（笔记库满额中止）才出现 -->
    <NotesMigrationBanner @migrated="onMigrated" />

    <NSpin
      v-if="notes.loading.value"
      class="np-loading"
      size="small"
    />
    <NEmpty
      v-else-if="notes.loadFailed.value"
      class="np-empty"
      size="small"
      :description="t('notes.panel.loadFailed')"
    />
    <template v-else>
      <div class="np-body">
        <!-- 管理侧栏（列表/搜索/回收站，子组件持有过滤与确认态）；
             @create = 空白区双击新建走本面板 createNoteAndFocus 同链 -->
        <NotesSidebar
          v-if="sidebarOpen"
          :notes="notes"
          :width="notesSidebarWidth"
          @create="createNoteAndFocus"
        />

        <!-- 侧栏宽度拖拽把手（P-20261112-9 S1，随侧栏显隐；键盘/双击语义在组件内） -->
        <SidebarResizer
          v-if="sidebarOpen"
          v-model="notesSidebarWidth"
          storage-key="sc.notes.sidebarWidth"
          :min="NOTES_SIDEBAR_W_MIN"
          :max="NOTES_SIDEBAR_W_MAX"
          :default-width="NOTES_SIDEBAR_W_DEFAULT"
          :label="t('notes.panel.sidebarResizeTip')"
        />

        <!-- 主编辑区 -->
        <div class="np-main">
          <!-- tab 条空白区双击新建（P-20261112-8）：dblclick 只认容器本体空白面；
               页签自带完整标题 title（超宽截断仍可读全文），兼防容器「双击新建」
               提示经 title 继承漏到页签悬停误导。页签本体双击 = 重命名（S2，见
               页签 @dblclick）。右缘溢出渐隐（S2 可滚提示）挂 np-tabs-fade -->
          <div
            v-if="notes.notes.value.length > 0"
            ref="tabsEl"
            class="np-tabs"
            :class="{ 'np-tabs-fade': tabsFadeRight }"
            data-testid="notes-tabs"
            :title="t('notes.panel.dblclickCreate')"
            :aria-label="t('notes.panel.dblclickCreate')"
            @dblclick="onTabsDblclick"
            @scroll.passive="updateTabsFade"
          >
            <button
              v-for="n in notes.notes.value"
              :key="n.id"
              class="np-tab"
              :class="{ active: n.id === notes.activeId.value }"
              :data-testid="'notes-tab-' + n.id"
              :title="noteTitle(n)"
              @click="notes.select(n.id)"
              @dblclick="onTabRename(n)"
            >
              <span class="np-tab-title">{{ noteTitle(n) }}</span>
              <span
                v-if="notes.saveStates[n.id] === 'dirty' || notes.saveStates[n.id] === 'error'"
                class="np-tab-dot"
                :class="{ error: notes.saveStates[n.id] === 'error' }"
              />
              <NIcon
                class="np-tab-close"
                size="12"
                :component="CloseOutline"
                :aria-label="t('notes.panel.trash')"
                @click.stop="onTrash(n.id)"
                @dblclick.stop
              />
            </button>
          </div>

          <!-- 标签行（P-20261112-7 S2）：当前篇 chips + 尾部「+」内联输入，
               增删 emit 转引擎 editTags 进防抖保存链（与内容变更同窗合并一次
               PUT）；零标签时仅显「+」轻量占位不占行高。chip 本体点击=按该
               标签过滤侧栏清单（S3，@filter 与侧栏徽记同链落引擎 setTagFilter） -->
          <NotesTagsRow
            v-if="notes.activeId.value"
            :tags="notes.activeTags.value"
            :all-tags="notes.allTags.value"
            @add="onTagAdd"
            @remove="onTagRemove"
            @filter="onTagFilter"
          />

          <!-- 编辑面恒在（空库时占位默认篇承载——「打开即可打字」单篇时代契约，
               首写经服务端 default-upsert 落真身） -->
          <div class="np-editor-area">
            <!-- 冲突条（覆盖保护三件套②：409 不静默覆盖，三动作裁决）。悬浮贴顶
                 （P-20261205-1 S5）：挂进编辑区脱出 flex 流，出现/消失不再推挤编辑区；
                 代价是盖住编辑区首行（待裁决态、遮挡优于跳动，见样式注记） -->
            <div
              v-if="notes.conflict.value"
              class="np-conflict"
              data-testid="notes-conflict"
            >
              <span class="np-conflict-text">{{ t('notes.panel.conflictDetected') }}</span>
              <span class="np-conflict-actions">
                <NButton
                  size="tiny"
                  type="warning"
                  secondary
                  data-testid="notes-conflict-overwrite"
                  @click="notes.resolveConflictOverwrite()"
                >{{ t('notes.panel.conflictOverwrite') }}</NButton>
                <NButton
                  size="tiny"
                  secondary
                  data-testid="notes-conflict-load"
                  @click="notes.resolveConflictLoadServer()"
                >{{ t('notes.panel.conflictLoad') }}</NButton>
                <NButton
                  size="tiny"
                  secondary
                  data-testid="notes-conflict-saveas"
                  @click="notes.resolveConflictSaveAsNew()"
                >{{ t('notes.panel.conflictSaveAs') }}</NButton>
              </span>
            </div>
            <textarea
              v-show="mode === 'edit' && notes.activeId.value"
              ref="editorRef"
              :value="notes.activeContent.value"
              class="np-editor"
              :placeholder="t('notes.panel.placeholder')"
              :aria-label="t('notes.panel.title')"
              data-testid="notes-editor"
              @input="notes.edit(notes.activeId.value, ($event.target as HTMLTextAreaElement).value)"
              @blur="notes.flushSave(notes.activeId.value)"
              @compositionstart="onCompositionStart"
              @compositionend="onCompositionEnd"
            />
            <NotesPreviewPane
              v-if="mode === 'preview'"
              :content="notes.activeContent.value"
            />
          </div>
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
/* 根自带弹性填充：宿主两形态（主区 flex 列 / overlay 卡片）直接撑满 */
.notes-panel {
  position: relative;
  flex: 1;
  min-height: 0;
  min-width: 0;
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  user-select: text;
}
.np-loading,
.np-empty {
  margin: auto;
}
.np-body {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
}
/* ── 主区 ── */
.np-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.np-tabs {
  display: flex;
  align-items: center;
  gap: 2px;
  padding: 4px 6px 0;
  overflow-x: auto;
  flex-shrink: 0;
  scrollbar-width: thin;
}
/* 右缘渐隐提示可滚（P-20261112-9-S2）：overflow-x 横滚且未滚到最右时由
   np-tabs-fade 挂上——遮罩只消费 alpha 通道，black 无主题色语义（主题适配
   红线不涉及；AppearanceSettings 终端预览卡同款先例，该处以 #000 入基线） */
.np-tabs-fade {
  -webkit-mask-image: linear-gradient(to right, black calc(100% - 16px), transparent);
  mask-image: linear-gradient(to right, black calc(100% - 16px), transparent);
}
.np-tab {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 180px;
  padding: 3px 8px;
  font-size: 12px;
  color: var(--text-secondary);
  background: transparent;
  border: 1px solid transparent;
  border-bottom: none;
  border-radius: 6px 6px 0 0;
  cursor: pointer;
  white-space: nowrap;
  transition: background-color var(--motion-fast) var(--ease-standard);
}
.np-tab:hover {
  background: var(--bg-hover);
}
.np-tab.active {
  background: var(--bg-hover);
  color: var(--text-primary);
  border-color: var(--border-default);
}
.np-tab-title {
  overflow: hidden;
  text-overflow: ellipsis;
}
.np-tab-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--accent-blue);
  flex-shrink: 0;
}
.np-tab-dot.error {
  background: var(--accent-red, #e05561);
}
.np-tab-close {
  border-radius: 3px;
  opacity: 0.4;
  cursor: pointer;
  flex-shrink: 0;
}
.np-tab-close:hover {
  opacity: 1;
  background: var(--bg-hover);
}
/* ── 冲突条（悬浮贴顶，P-20261205-1 S5）──
   absolute 挂到 .np-editor-area（position:relative）贴顶首子层，脱出 .np-main 的
   flex 流：出现/消失不再推挤编辑区（原流式块每现一次编辑区整体下跳一行高，窄屏
   文案换行时更多）。取舍：会盖住编辑区首行——冲突挂起是待裁决态且用户多在文末
   续写，遮挡优于跳动。z-index 盖过 textarea/预览面；底色表达式不变（回落值
   --bg-hover 六主题均为不透明色，遮得住下层文本——悬浮层必须实底） */
.np-conflict {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  z-index: 2;
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 6px 10px;
  background: var(--bg-warn, var(--bg-hover));
  border-bottom: 1px solid var(--border-default);
}
.np-conflict-text {
  font-size: 11px;
  color: var(--text-primary);
}
.np-conflict-actions {
  display: flex;
  gap: 6px;
  margin-left: auto;
}
/* ── 编辑面 ── */
.np-editor-area {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
/* 编辑面：大区域形态字号/留白上调一档（窄条时代 12px 在主区宽度下过挤） */
.np-editor {
  flex: 1;
  min-height: 0;
  width: 100%;
  border: none;
  outline: none;
  resize: none;
  padding: 14px 18px;
  background: transparent;
  color: var(--text-primary);
  font-family: var(--font-mono, monospace);
  font-size: 13px;
  line-height: 1.65;
}
.np-editor::placeholder {
  /* 占位符统一走辅助文字档（P-20261019-4），双底 ≥4.5 */
  color: var(--text-muted);
}
</style>
