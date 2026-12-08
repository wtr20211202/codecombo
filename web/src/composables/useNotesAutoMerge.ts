import { mergeNoteConflict } from '../utils/notesMerge'
import { shouldShowToast } from '../utils/toastDedupe'
import type { NoteSaveState } from './useNotesConflicts'
import { unconfirmedOf, type NotesConflictPayload, type NotesUnconfirmedRing } from './useNotesSaveLane'

/**
 * 真冲突自动合并（P-20261205-2，自 useNotesMulti 拆出——域拆模块、跨模块引用经
 * 显式 deps 注入，与 useNotesConflicts/useNotesSaveLane 同款装配契约；依赖单向，
 * 不回引引擎、不碰 api/client）。
 *
 * 剩余的 409 是「真有人改了正文」，其中外部纯尾追加（agent 沉淀节 / 另一标签页
 * 追加，与 ops 手册 notes-global 写法同构）与本地任意位置编辑结构上不相交——经
 * mergeNoteConflict（utils/notesMerge，严格尾追加口径）合并不必逼人裁决；外部
 * 删除/替换/中段插入仍回落冲突条三动作（宁可问不瞎合）。
 *
 * 车道内 409 处理没有既有换装链的「面板先快照、再 await 引擎」时点（409 在异步
 * catch 里），故倒转依赖：换装桥由面板注册，本模块写回 contents 前后回调桥——
 * 桥承接选区快照/恢复与 IME 合成态，本模块不碰 DOM。
 */

/** 编辑面现场快照（换装桥 capture 形态：值 + 选区偏移，textarea 直读直写） */
export interface NotesEditorSnapshot {
  value: string
  selectionStart: number
  selectionEnd: number
}

/** 自动合并换装桥（面板挂载注册/卸载置空；引擎侧经本模块间接持有） */
export interface NotesAutoMergeBridge {
  /** 合并写回 contents 前快照编辑面现场；非活动篇/编辑器未挂载/非编辑模式返回
   *  null（无 DOM 面可恢复，桥侧零动作） */
  capture: (noteId: string) => NotesEditorSnapshot | null
  /** IME 合成进行中（compositionstart→end 之间）→ true = 合并暂缓落面 */
  isComposing: () => boolean
  /** 合并写回 contents 之后同步回调（Vue 冲刷前——setRangeText 文末追加保撤销栈
   *  的窗口期）；桥内部负责 nextTick 后按快照偏移恢复选区（合并只在光标之后追加、
   *  前缀不变，原偏移成立） */
  onMergedWrite: (noteId: string, snap: NotesEditorSnapshot | null, merged: string) => void
}

/** 自动合并 deps：引擎装配期显式传入（全部为引擎内已就绪的引用/闭包） */
export interface NotesAutoMergeDeps {
  contents: Record<string, string>
  /** 祖先正文（与基准成对推进，setBase 单写入口） */
  baseContents: Record<string, string>
  unconfirmed: NotesUnconfirmedRing
  saveStates: Record<string, NoteSaveState>
  /** 乐观基准推进的唯一写入口（合并重基与假冲突自愈/裁决同门） */
  setBase: (noteId: string, updatedAt: string, content: string) => void
  /** 暂缓合并续存落盘（合成结束 applyHeld 调用；引擎 flushSave） */
  flushSave: (noteId: string) => Promise<void>
  /** 防御路径：续存重算不可合并回常规防抖链（撞条照常裁决） */
  scheduleSave: (noteId: string) => void
  message: { info: (content: string) => void }
  t: (key: string) => string
}

export function createNotesAutoMerge(deps: NotesAutoMergeDeps) {
  let bridge: NotesAutoMergeBridge | null = null
  /** 暂缓中的合并（IME 合成期登记）：至多一条，同篇再 409 以最新载荷覆盖 */
  let held: { noteId: string; serverContent: string; serverUpdatedAt: string } | null = null

  /** 换装桥注册（面板挂载/卸载时调用；引擎单例跨宿主存活，卸载置空防悬挂 DOM 引用） */
  function setBridge(b: NotesAutoMergeBridge | null): void {
    bridge = b
  }

  /** 该篇是否有暂缓中的合并（引擎 edit/flushSave 门控读取面） */
  function isHeld(noteId: string): boolean {
    return held?.noteId === noteId
  }

  /** 篇移出引擎时随篇清理（悬挂的暂缓合并不得复活已删篇） */
  function clearHeld(noteId: string): void {
    if (held?.noteId === noteId) held = null
  }

  /** 车道 409 第三判闭包（deps.tryAutoMerge 注入面）：祖先候选 = 基准祖先正文 +
   *  未确认发送环各发（trimEnd 归一与最长前缀闸在纯函数内）；合并非 null 即写回
   *  contents（换装桥承接选区）并经 setBase 成对重基——重试轮 buildBody 自此取到
   *  合并正文，409 链与未确认发送环按常规登记。IME 合成期不写回（程序化换值会
   *  打断中文输入）：登记暂缓、saving 复位 dirty、车道 'held' 收尾 */
  function tryAutoMerge(noteId: string, payload: NotesConflictPayload): 'merged' | 'held' | null {
    const base = deps.baseContents[noteId]
    const local = deps.contents[noteId]
    if (base === undefined || local === undefined) return null // 祖先未知/篇已移出：无凭据不放宽
    if (bridge?.isComposing()) {
      held = { noteId, serverContent: payload.currentContent, serverUpdatedAt: payload.currentUpdatedAt }
      deps.saveStates[noteId] = 'dirty'
      return 'held'
    }
    const merged = mergeNoteConflict([base, ...unconfirmedOf(deps.unconfirmed, noteId)], payload.currentContent, local)
    if (merged === null) return null
    applyMerged(noteId, merged, payload.currentUpdatedAt)
    return 'merged'
  }

  /** 写回 + 重基 + 可见反馈（tryAutoMerge 与 applyHeld 共用）：合并属程序化换值
   *  （undo 栈可能重置），info 提示让「正文多了一段」有解释；提示在写回时点单点
   *  发出（即时路径与暂缓续存路径共用），同文案 5s 去重。提示先行于重试收口：合并
   *  轮重试几乎必成（基准刚对齐），若再撞冲突条由裁决面接管——罕见面不做二次撤回 */
  function applyMerged(noteId: string, merged: string, serverUpdatedAt: string): void {
    const snap = bridge?.capture(noteId) ?? null
    deps.contents[noteId] = merged
    bridge?.onMergedWrite(noteId, snap, merged)
    deps.setBase(noteId, serverUpdatedAt, merged)
    if (shouldShowToast('notes-panel:autoMerged')) deps.message.info(deps.t('notes.panel.autoMerged'))
  }

  /** 暂缓合并续存（面板在 compositionend 时调用——时点由呈现层驱动）：以当前编辑
   *  面正文对暂缓载荷重算合并（合成提交的文字已进 contents，追加面不变仍是纯尾
   *  追加形态），合并非 null 即写回+重基并续存落盘 */
  function applyHeld(): void {
    const h = held
    held = null
    if (!h) return
    const base = deps.baseContents[h.noteId]
    const local = deps.contents[h.noteId]
    if (base === undefined || local === undefined) return // 篇已移出：随篇清理
    const merged = mergeNoteConflict([base, ...unconfirmedOf(deps.unconfirmed, h.noteId)], h.serverContent, local)
    if (merged === null) {
      deps.scheduleSave(h.noteId) // 防御：重算不可合并回常规链（撞条照常裁决）
      return
    }
    applyMerged(h.noteId, merged, h.serverUpdatedAt)
    void deps.flushSave(h.noteId)
  }

  return { setBridge, isHeld, clearHeld, tryAutoMerge, applyHeld }
}

export type NotesAutoMerge = ReturnType<typeof createNotesAutoMerge>
