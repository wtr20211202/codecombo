import type { Ref } from 'vue'
import type { MultiNoteMeta } from '../api/client'
import { notesGlobalApi } from '../api/client'

/**
 * 笔记冲突三动作（P-20261107-5 自 useNotesMulti 拆出，openfiles 域拆分同款
 * 装配契约：域拆模块、跨模块引用经显式 deps 注入，依赖单向——本模块只依
 * api/client，不回引引擎）。
 *
 * 覆盖保护三件套的裁决半边：409 由引擎侧 handleConflict 挂起冲突现场后，人经
 * 三动作处置——①用我的覆盖（丢 baseUpdatedAt 直写，显式意图）②载入服务端
 * 版本（本地未保存编辑让位）③另存为新篇（多文档独有逃生门，本地内容不丢）。
 * P-20261108-3 单库化后写目标恒为 /api/notes 族（原按挂起编辑归属作用域选
 * 项目/全局端点的分支随双源切换退役）。
 *
 * 标签裁决链（P-20261112-7 S2 评审修订点）：409 挂起期间未落盘的本地标签编辑
 * （tagsDirty 挂起）在三动作路径各自承接，不静默丢弃——
 *   ①用我的覆盖：携 content+tags 一并写回（无挂起标签编辑仍不带 tags，nil
 *     保全他窗标签）；
 *   ②载入服务端版本：本地标签编辑一并放弃，编辑面标签回落 409 快照
 *     currentTags（异常缺省回退清单 meta.tags）；
 *   ③另存为新篇：本地标签随篇带去新篇（空标签不携——新建篇无标签）。
 */

/** 保存态（per-note 状态机——dirty/saving/error 互不牵连） */
export type NoteSaveState = 'idle' | 'dirty' | 'saving' | 'error'

/** 冲突现场（409 notes.conflict 响应载荷；挂起期间至多一条——冲突条是模态裁决面） */
export interface NotesConflictState {
  noteId: string
  currentContent: string
  currentUpdatedAt: string
  /** 服务端当前标签（P-20261112-7 S2：409 快照三字段自洽；「载入服务端版本」
   *  放弃本地标签编辑的回落真值。旧服务端载荷缺省——回退清单 meta 兜底） */
  currentTags?: string[]
}

/** 冲突动作 deps：引擎装配期显式传入（全部为引擎内已就绪的引用/闭包） */
export interface NotesConflictDeps {
  conflict: Ref<NotesConflictState | null>
  contents: Record<string, string>
  /** 乐观基准推进的唯一写入口（P-20261205-1）：updatedAt 与其对应的服务端正文
   *  成对写——裁决后的基准推进不得只写时间戳（409 自愈分类依赖祖先正文与基准
   *  严格对应） */
  setBase: (noteId: string, updatedAt: string, content: string) => void
  tags: Record<string, string[]>
  tagsDirty: Record<string, boolean>
  saveStates: Record<string, NoteSaveState>
  notes: Ref<MultiNoteMeta[]>
  /** 保存成功回写（内容/基准/状态/清单序，引擎单点）；tagsSynced=本请求携 tags；
   *  sentContent=本发请求正文（祖先正文快照源） */
  applySaved: (n: { id: string; title: string; updatedAt: string; size?: number; tags?: string[] }, tagsSynced: boolean, sentContent: string) => void
  createNote: (title?: string) => Promise<MultiNoteMeta | null>
  edit: (noteId: string, content: string) => void
  editTags: (noteId: string, next: string[]) => void
  flushSave: (noteId: string) => Promise<void>
  /** 递增 per-note 在途令牌：裁决前使 409 挂起期间 editTags 排出的防抖重试
   *  PUT 的迟到响应过期（乱序守卫丢弃），不重挂冲突条打断已完成的裁决 */
  bumpSaveToken: (noteId: string) => void
  message: { error: (content: string) => void }
  t: (key: string) => string
}

export function createNotesConflictResolvers(deps: NotesConflictDeps) {
  const { conflict, contents, setBase, tags, tagsDirty, saveStates, notes, applySaved, createNote, edit, editTags, flushSave, bumpSaveToken, message, t } = deps

  /** 冲突动作①：用我的覆盖（丢 baseUpdatedAt 直写——显式意图）。挂起期间
   *  未落盘的本地标签编辑随载荷一并写回（tagsDirty 判据；无挂起标签编辑不带
   *  tags——nil 不动他窗标签，与服务端三态语义同源）。P-20261205-1：刻意不进
   *  保存车道即时直发（无基准不会 409，不受车道在途请求阻塞），乱序安全仍靠
   *  bumpSaveToken 令牌守卫 */
  async function resolveConflictOverwrite(): Promise<void> {
    const cf = conflict.value
    if (!cf) return
    bumpSaveToken(cf.noteId) // 在途重试 PUT 的迟到 409 过期（本动作已接管写回）
    const carryTags = tagsDirty[cf.noteId] === true
    const sentContent = contents[cf.noteId] ?? '' // 请求正文快照（祖先正文源）——发送前取值
    conflict.value = null
    saveStates[cf.noteId] = 'saving'
    try {
      const res = await notesGlobalApi.save(cf.noteId, {
        content: sentContent,
        ...(carryTags ? { tags: tags[cf.noteId] ?? [] } : {}),
      })
      applySaved(res.data, carryTags, sentContent)
    } catch (e) {
      saveStates[cf.noteId] = 'error'
      message.error((e as { userMessage?: string }).userMessage || t('notes.panel.saveFailed'))
    }
  }

  /** 冲突动作②：载入服务端版本（本地未保存编辑让位——用户显式选择）。本地
   *  标签编辑一并放弃：编辑面标签回落 409 快照 currentTags（S2 裁决链——
   *  冲突条文案明示；旧载荷缺省回退清单 meta.tags 兜底），tagsDirty 复位 */
  function resolveConflictLoadServer(): void {
    const cf = conflict.value
    if (!cf) return
    bumpSaveToken(cf.noteId) // 同步回落：在途重试 PUT 的迟到 409 过期
    contents[cf.noteId] = cf.currentContent
    setBase(cf.noteId, cf.currentUpdatedAt, cf.currentContent)
    tags[cf.noteId] = cf.currentTags ?? notes.value.find(n => n.id === cf.noteId)?.tags ?? []
    tagsDirty[cf.noteId] = false
    saveStates[cf.noteId] = 'idle'
    conflict.value = null
  }

  /** 冲突动作③：另存为新篇（多文档独有逃生门——本地内容不丢，冲突篇留服务端态）。
   *  本地标签（含挂起编辑）随篇带去新篇：editTags 走同一归一化，与内容合并进
   *  同一次 flushSave（新篇 PUT 一次携 content+tags）；空标签不携。
   *  原篇回落时机（P-20261205-1 车道化后收紧）：createNote 成功即回落、不等新篇
   *  落盘（新篇保存失败也不改变原篇已让位的事实）。回落前再递增一次令牌——点动作
   *  到 createNote 返回的等待窗内，原篇挂起重试的 trailing 会带着旧基准补发并在
   *  返回后迟到一枚 409；同时清掉窗内被它重挂的原篇冲突条（否则原篇已 idle 而
   *  冲突条常驻）。createNote 失败则原篇原样保留（本地内容不动，冲突可由下一轮
   *  重试重挂） */
  async function resolveConflictSaveAsNew(): Promise<void> {
    const cf = conflict.value
    if (!cf) return
    const local = contents[cf.noteId] ?? ''
    const localTags = tags[cf.noteId] ?? []
    const meta = notes.value.find(n => n.id === cf.noteId)
    bumpSaveToken(cf.noteId) // 原篇回落不经网络：在途重试 PUT 的迟到 409 过期
    conflict.value = null
    const created = await createNote(meta?.title ? `${meta.title} · ${t('notes.panel.conflictCopySuffix')}` : t('notes.panel.conflictCopySuffix'))
    if (!created) return
    // 原篇回落服务端版本（冲突已由新篇承接；不经 conflict.value——它已清空，
    // 指定捕获的冲突现场复位）。本地标签编辑一并放弃：回落 409 快照 currentTags
    bumpSaveToken(cf.noteId)
    contents[cf.noteId] = cf.currentContent
    setBase(cf.noteId, cf.currentUpdatedAt, cf.currentContent)
    tags[cf.noteId] = cf.currentTags ?? meta?.tags ?? []
    tagsDirty[cf.noteId] = false
    saveStates[cf.noteId] = 'idle'
    clearConflictOf(cf.noteId)
    edit(created.id, local)
    if (localTags.length > 0) editTags(created.id, localTags)
    await flushSave(created.id)
  }

  /** 清掉指定篇的挂起冲突（当前挂起的正是它才清）。独立函数读 conflict.value——
   *  内联在「另存为新篇」里会被 TS 按先前的 `conflict.value = null` 收窄成 never
   *  （await 期间可被车道重挂，类型系统看不见） */
  function clearConflictOf(noteId: string): void {
    if (conflict.value && conflict.value.noteId === noteId) conflict.value = null
  }

  return { resolveConflictOverwrite, resolveConflictLoadServer, resolveConflictSaveAsNew }
}
