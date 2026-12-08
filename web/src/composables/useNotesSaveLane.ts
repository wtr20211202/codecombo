import type { NoteSaveState } from './useNotesConflicts'

/**
 * 笔记保存串行车道 + 409 自冲突自愈（P-20261205-1，自 useNotesMulti 拆出）。
 *
 * 装配契约与 useNotesConflicts 同款：域拆模块、跨模块引用经显式 deps 注入，依赖
 * 单向——本模块不回引引擎、不碰 api/client（请求体组装与发送面由引擎注入）。
 * 引擎只留 flushSave/renameNote 委派与 applySaved/handleConflict 两个既有收口。
 *
 * ── 根修①：per-note 保存串行车道 ──
 * 原 flushSave 唯一的并发门是状态检查，而 edit() 在保存途中把状态重新置 dirty——
 * 防抖定时器再次到期、textarea 失焦、Ctrl+S、切后台/卸载 flushAll 任一触发都会在
 * 上一发 PUT 仍在途时发出第二发；第二发的 baseUpdatedAt 仍是旧基准（基准只在上一
 * 发响应里刷新），服务端严格时间戳比对必 409，且上一发响应随后被乱序令牌守卫
 * 丢弃、基准永远刷不回来——冲突条里的「服务端版本」正是本窗自己刚存的内容。
 * 车道语义：该篇有 PUT 在途时不发请求，登记 trailing 挂到在途链之后（在途失败不
 * 阻断 trailing）；多次 trailing 收敛为一发；补发时点重新复查状态与基准（必携已
 * 刷新基准）。失焦/Ctrl+S/flushAll 的「全部落盘」等待语义由返回的链式 promise 兜住。
 *
 * ── 根修②③：409 自冲突自愈 ──
 * 两类假冲突（服务端其实就是本窗某一发 / 正文未变仅元数据被推进）经
 * classifyNotesConflict 判定后静默重基重试，不挂冲突条不弹 toast；真冲突仍走引擎
 * handleConflict 挂条，且挂条即丢弃已登记的 trailing（error 态留待用户新输入触发
 * 的防抖重试或裁决——避免每次真冲突多一发必 409 的请求）。比对面是引擎注入的
 * 两份非响应式追踪：
 *   · unconfirmed——未确认发送环：经引擎发出的内容 PUT 发送时登记正文，applySaved
 *     成功即整环清空（车道内严格串行，环内只留响应未确认的少数几发——误判面与
 *     内存同收；连续失败封顶淘汰最旧）；
 *   · baseContents——祖先正文：bases[noteId] 对应的服务端正文（与基准成对推进）。
 *
 * ── 车道外即时直发（评审必改③，刻意不进车道）──
 * 冲突动作①「用我的覆盖」不带基准不会 409；beforeunload keepalive fetch 绕开 axios。
 * 两者的乱序安全仍靠 saveTokens 令牌守卫（bumpSaveToken 不退役）——裁决动作递增
 * 令牌使车道内在途/挂起重试的迟到 409 过期，不重挂已完成的裁决。
 */

// ══════════ 409 分类纯函数（导出供直测；三方合并第三判经 tryAutoMerge 注入）══════════

/** 409 notes.conflict 载荷（双形态归一后的服务端当前文档快照） */
export interface NotesConflictPayload {
  currentContent: string
  currentUpdatedAt: string
  currentTags?: string[]
  /** 载荷是否携带 currentContent 字段（缺省时 currentContent 取空串——仅够冲突条
   *  「载入服务端版本」兜底，自愈分类无凭据不放宽） */
  hasContent: boolean
}

/**
 * 从保存失败里取 409 notes.conflict 载荷；非该形态返回 null。
 * 错误形态双认：api/http.ts 响应拦截器把 axios 错误重铸为 AppError（status/data
 * 平铺，data=响应体结构化载荷）——真实链路形态；axios 原形（response.*）留作兜底
 * （单测桩直注 axios 形态）。
 */
export function notesConflictPayload(e: unknown): NotesConflictPayload | null {
  const err = e as {
    status?: number
    data?: { code?: string; currentContent?: string; currentUpdatedAt?: string; currentTags?: string[] }
    response?: { status?: number; data?: { code?: string; currentContent?: string; currentUpdatedAt?: string; currentTags?: string[] } }
  }
  const status = err?.response?.status ?? err?.status
  const payload = err?.response?.data ?? err?.data
  if (status !== 409 || payload?.code !== 'notes.conflict') return null
  return {
    currentContent: payload?.currentContent ?? '',
    currentUpdatedAt: payload?.currentUpdatedAt ?? '',
    currentTags: payload?.currentTags,
    hasContent: typeof payload?.currentContent === 'string',
  }
}

/**
 * 409 分类三态：
 *   · self-echo——服务端当前正文 ∈ 本窗未确认发送环（响应丢失/连接重置/实例切换取消
 *     后服务端其实已落盘、重叠第二发：重试携旧基准撞上自己那一发）；
 *   · metadata-only——服务端当前正文 === 基准时刻的服务端正文（他端仅改标题/标签，
 *     服务端对元数据写同样刷 updatedAt，正文逐字节未变也 409）；
 *   · true-conflict——其余一律真冲突（冲突条裁决，绝不静默覆盖）。
 * 祖先正文未知（undefined）时只认 self-echo——无凭据不放宽。
 */
export type NotesConflictVerdict = 'self-echo' | 'metadata-only' | 'true-conflict'

export interface NotesConflictClassifyInput {
  /** 409 载荷的服务端当前正文 */
  currentContent: string
  /** 本窗已发出、响应未确认的正文（未确认发送环快照） */
  unconfirmed: readonly string[]
  /** bases[noteId] 对应的服务端正文（祖先正文）；未知 = undefined */
  baseContent: string | undefined
}

export function classifyNotesConflict(input: NotesConflictClassifyInput): NotesConflictVerdict {
  if (input.unconfirmed.includes(input.currentContent)) return 'self-echo'
  if (input.baseContent !== undefined && input.currentContent === input.baseContent) return 'metadata-only'
  return 'true-conflict'
}

/** 自愈重试轮数上限：首发之外至多再补 2 轮（每轮重基后仍是假冲突才继续——正常
 *  一轮即收敛；上限防「重基→再 409→再重基」在服务端持续被写的场景下空转） */
export const NOTES_CONFLICT_SELF_HEAL_MAX = 2

// ══════════ 未确认发送环（per-note，非响应式）══════════

/** noteId → 已发出、响应未确认的正文（发送序） */
export type NotesUnconfirmedRing = Map<string, string[]>

/** 环容量上限：车道内严格串行，正常只留响应未确认的一两发；连续失败（离线连打）
 *  每发登记一条——封顶防无界增长（单篇正文上限 256KB），超限淘汰最旧一发（被淘汰
 *  的那一发若恰是服务端已落盘的版本，后续撞上会回落冲突条——诚实边界） */
export const NOTES_UNCONFIRMED_RING_MAX = 4

/** 发送时登记正文（引擎发出的内容 PUT 每发一条） */
export function pushUnconfirmed(ring: NotesUnconfirmedRing, noteId: string, content: string): void {
  const list = ring.get(noteId) ?? []
  list.push(content)
  while (list.length > NOTES_UNCONFIRMED_RING_MAX) list.shift()
  ring.set(noteId, list)
}

/** 整环清空（applySaved 成功——落盘确认后此前的发送全部作废，误判面与内存同收） */
export function clearUnconfirmed(ring: NotesUnconfirmedRing, noteId: string): void {
  ring.delete(noteId)
}

/** 该篇未确认正文快照（只读；空 = 无在途未确认发送） */
export function unconfirmedOf(ring: NotesUnconfirmedRing, noteId: string): readonly string[] {
  return ring.get(noteId) ?? []
}

// ══════════ 保存串行车道 ══════════

/** 内容 PUT 请求体（组装面在引擎——车道执行时点取值，必携已刷新基准与本地最新正文） */
export interface NotesSaveBody {
  content: string
  title?: string
  tags?: string[]
  baseUpdatedAt?: string
}

/** PUT 成功响应 data 的引擎消费面（applySaved 入参形态） */
export interface NotesSavedNote {
  id: string
  title: string
  updatedAt: string
  size?: number
  tags?: string[]
}

/** 该篇保存车道追踪面只读快照（引擎经 saveLaneState 暴露；生产模板不消费） */
export interface NotesSaveLaneState {
  /** 乐观校验基准（bases[noteId]） */
  baseUpdatedAt: string | undefined
  /** 基准对应的服务端正文（baseContents[noteId]） */
  baseContent: string | undefined
  /** 已发出、响应未确认的正文（发送序只读副本） */
  unconfirmed: readonly string[]
  /** 该篇车道忙（PUT 在途或 trailing 待补发） */
  busy: boolean
}

/**
 * 一次车道步骤的结局：
 *   saved——落盘确认（onSaved 已收口）；conflict——真冲突（onConflict 已挂条）；
 *   failed——非 409 失败（onFailed 已收口）；noop——起点复查无挂起修改，零请求；
 *   stale——在途响应抵达时令牌已被裁决动作递增，过期不落地（状态由接管方持有）；
 *   held——409 可自动合并但暂缓落面（P-20261205-2，IME 合成期）：零请求收尾，
 *   合并在合成结束由引擎 applyHeldAutoMerge 续存落盘
 */
export type NotesSaveOutcome = 'saved' | 'conflict' | 'failed' | 'noop' | 'stale' | 'held'

/** 车道 deps：引擎装配期显式传入（全部为引擎内已就绪的引用/闭包） */
export interface NotesSaveLaneDeps {
  /** 各篇保存态（per-note 状态机）：车道写 saving，成功/失败态由收口回调落定 */
  saveStates: Record<string, NoteSaveState>
  /** per-note 在途令牌（与冲突裁决动作共用）：每次发送递增，响应抵达时比对——
   *  裁决动作 bumpSaveToken 后的迟到响应即过期 */
  saveTokens: Map<string, number>
  /** 乐观校验基准（updatedAt）与其对应的服务端正文——成对推进；自愈重基写这里 */
  bases: Record<string, string>
  baseContents: Record<string, string>
  /** 未确认发送环（引擎持有、applySaved 成功整环清空——注入访问） */
  unconfirmed: NotesUnconfirmedRing
  /** 组装请求体（每轮发送前调用——取本地最新正文与当前基准；title 仅改名轮携带） */
  buildBody: (noteId: string, opts: { title?: string }) => NotesSaveBody
  /** 内容 PUT（flushSave 与 renameNote 共用同一发送面） */
  send: (noteId: string, body: NotesSaveBody) => Promise<{ data: NotesSavedNote }>
  /** 成功收口（引擎 applySaved）：sentContent = 本发请求正文（祖先正文快照源） */
  onSaved: (noteId: string, data: NotesSavedNote, ctx: { tagsSynced: boolean; sentContent: string }) => void
  /** 真冲突收口（引擎 handleConflict——挂冲突条 + error 态）；载荷已归一，错误本体
   *  不再下传（冲突条三动作只消费载荷快照） */
  onConflict: (noteId: string, payload: NotesConflictPayload) => void
  /** 非 409 失败收口（引擎 error 态 + toast）；rename = 本发是改名（失败文案走改名语义） */
  onFailed: (noteId: string, e: unknown, ctx: { rename: boolean }) => void
  /** 真冲突的严格尾追加三方合并尝试（P-20261205-2 第三判，引擎闭包注入）：
   *  'merged'——已写回 contents 并重基（基准=载荷 currentUpdatedAt、祖先正文=merged），
   *  车道当轮重试（正文经 buildBody 取到合并结果）；'held'——可合并但暂缓落面
   *  （IME 合成期，闭包已登记暂缓），车道零请求收尾；null——不可合并（外部删除/
   *  替换/中段插入），回落冲突条。可选 deps：未注入（直测桩）即恒 null 走冲突条 */
  tryAutoMerge?: (noteId: string, payload: NotesConflictPayload) => 'merged' | 'held' | null
}

/** trailing 槽的待办合并面：同篇至多一个槽，后到的登记并入（多次 trailing 收敛为一发） */
interface TrailingWant {
  /** 有待补发的内容保存（flushSave 登记；补发时点复查状态，无挂起修改即 noop） */
  flush: boolean
  /** 有待补发的改名标题（后到覆盖先到——同篇只留最新标题；改名不受保存态门控） */
  renameTitle?: string
}

interface Deferred {
  promise: Promise<NotesSaveOutcome>
  resolve: (o: NotesSaveOutcome) => void
}

interface TrailingSlot extends Deferred {
  want: TrailingWant
}

function deferred(): Deferred {
  let resolve!: (o: NotesSaveOutcome) => void
  const promise = new Promise<NotesSaveOutcome>((res) => { resolve = res })
  return { promise, resolve }
}

export function createNotesSaveLane(deps: NotesSaveLaneDeps) {
  const { saveStates, saveTokens, bases, baseContents, unconfirmed } = deps
  // per-note 在途链身份与 trailing 槽（非响应式——纯调度面）。链身份取哨兵对象：
  // 收链时按身份比对删除，不误删接棒的新链
  const lanes = new Map<string, symbol>()
  const trailing = new Map<string, TrailingSlot>()

  /**
   * 执行一次保存步骤（含自愈重试循环）。返回即表示本步已收口（或过期不落地）。
   * 自愈期间状态保持 saving——冲突条与 toast 均不出现。
   */
  async function step(noteId: string, want: TrailingWant): Promise<NotesSaveOutcome> {
    const rename = want.renameTitle !== undefined
    // 起点复查：纯内容保存已无挂起修改（在途那发已带走，或裁决已收口）→ 空操作；
    // 改名不受保存态门控——标题变更本身是待落盘修改，idle 篇也要发出
    const st = saveStates[noteId]
    if (!rename && st !== 'dirty' && st !== 'error') return 'noop'

    const token = (saveTokens.get(noteId) ?? 0) + 1
    saveTokens.set(noteId, token)
    saveStates[noteId] = 'saving'
    for (let round = 0; ; round++) {
      try {
        const body = deps.buildBody(noteId, { title: want.renameTitle })
        pushUnconfirmed(unconfirmed, noteId, body.content)
        const data = (await deps.send(noteId, body)).data
        if (saveTokens.get(noteId) !== token) return 'stale' // 裁决动作已接管：迟到响应不落地
        deps.onSaved(noteId, data, { tagsSynced: body.tags !== undefined, sentContent: body.content })
        return 'saved'
      } catch (e) {
        if (saveTokens.get(noteId) !== token) return 'stale'
        const payload = notesConflictPayload(e)
        if (payload) {
          const verdict = classifyNotesConflict({
            currentContent: payload.currentContent,
            unconfirmed: unconfirmedOf(unconfirmed, noteId),
            baseContent: baseContents[noteId],
          })
          // 自愈另要求载荷可重基：缺 currentUpdatedAt 的 409 发出去只会换来 400，
          // 缺 currentContent 无从分类——一律走真冲突
          const healable = verdict !== 'true-conflict'
            && payload.hasContent && payload.currentUpdatedAt !== ''
          if (healable && round < NOTES_CONFLICT_SELF_HEAL_MAX) {
            // 静默重基：基准对齐服务端现状，下一轮以本地最新正文重试（改名轮保留标题）
            bases[noteId] = payload.currentUpdatedAt
            baseContents[noteId] = payload.currentContent
            continue
          }
          // 第三判（P-20261205-2）：真冲突先试严格尾追加三方合并——外部纯尾追加与
          // 本地编辑结构不相交，合并不必逼人裁决。写回与重基在引擎闭包内（setBase
          // 成对写），车道只按结局分流；重试轮共用自愈轮数上限（合并轮之后仍 409
          // 回落冲突条）
          const attempt = (verdict === 'true-conflict'
            && payload.hasContent && payload.currentUpdatedAt !== ''
            && round < NOTES_CONFLICT_SELF_HEAL_MAX)
            ? deps.tryAutoMerge?.(noteId, payload) ?? null
            : null
          if (attempt === 'merged') continue
          if (attempt === 'held') return 'held' // 暂缓落面：合成的输入法不被打断，落盘由引擎在合成结束续存
          deps.onConflict(noteId, payload)
          return 'conflict'
        }
        // onSaved 抛出（落盘后回写失败的编程错误）同走此处：error 态 + toast——
        // 与拆分前 flushSave 的 catch 分支等价（调用方契约仍是永不 reject）
        deps.onFailed(noteId, e, { rename })
        return 'failed'
      }
    }
  }

  /**
   * 在途链主循环：执行首发 → 依次取走并执行 trailing 槽 → 槽空即收链。
   * 「取槽」与「收链」之间无 await：期间不可能有新登记漏接——登记要么落在取槽前
   * （本趟接走），要么落在收链后（新链）。
   */
  async function runChain(noteId: string, chain: symbol, first: TrailingWant, firstD: Deferred): Promise<void> {
    let current: Deferred | null = firstD
    try {
      let outcome = await step(noteId, first)
      firstD.resolve(outcome)
      for (;;) {
        const slot = trailing.get(noteId)
        if (!slot) break
        trailing.delete(noteId)
        // 真冲突收口后 trailing 不自动重试（评审必改⑤）：error 态留待用户新输入触发
        // 的防抖重试或裁决——补发只会再撞一发必 409 的请求。held 同样收链不补发：
        // 落盘由暂缓持有方在合成结束续存（期间引擎 flushSave/edit 排程已被门控）
        if (outcome === 'conflict' || outcome === 'held') {
          slot.resolve(outcome)
          break
        }
        current = slot
        outcome = await step(noteId, slot.want)
        slot.resolve(outcome)
      }
    } catch (e) {
      // 仅收口回调自身抛出（onFailed/onConflict 内的提示面故障）会抵达——先结算全部
      // 等待者（失焦/flushAll/改名不得永久悬挂），再显式留痕不吞
      current?.resolve('failed')
      const rest = trailing.get(noteId)
      if (rest) {
        trailing.delete(noteId)
        rest.resolve('failed')
      }
      console.error('[NotesSaveLane] save step crashed', noteId, e)
    } finally {
      if (lanes.get(noteId) === chain) lanes.delete(noteId)
    }
  }

  function enqueue(noteId: string, want: TrailingWant): Promise<NotesSaveOutcome> {
    if (!lanes.has(noteId)) {
      const first = deferred()
      const chain = Symbol('notes-save-lane')
      // 先占车道再起跑：step 同步段（组请求体/发起请求）里若再入 enqueue 也看到「忙」
      lanes.set(noteId, chain)
      void runChain(noteId, chain, want, first)
      return first.promise
    }
    // 忙：并入 trailing 槽（同篇至多一个——多次 trailing 收敛为一发，内容与改名合并）
    let slot = trailing.get(noteId)
    if (!slot) {
      slot = { ...deferred(), want: { flush: false } }
      trailing.set(noteId, slot)
    }
    if (want.flush) slot.want.flush = true
    if (want.renameTitle !== undefined) slot.want.renameTitle = want.renameTitle
    return slot.promise
  }

  /** 该篇车道忙（PUT 在途或 trailing 待补发） */
  function isBusy(noteId: string): boolean {
    return lanes.has(noteId)
  }

  /**
   * 篇移出引擎（回收站/彻底删除）：丢弃 trailing、清未确认发送环、递增令牌使在途
   * 请求的迟到响应作废——不把已移除篇的基准与状态回写复活。
   */
  function forget(noteId: string): void {
    const slot = trailing.get(noteId)
    if (slot) {
      trailing.delete(noteId)
      slot.resolve('noop')
    }
    clearUnconfirmed(unconfirmed, noteId)
    saveTokens.set(noteId, (saveTokens.get(noteId) ?? 0) + 1)
  }

  /** 该篇追踪面只读快照：基准与祖先正文成对读出、未确认发送环（发送序副本）、
   *  车道忙闲——测试与后续提案（严格尾追加三方合并）的接入读取面 */
  function state(noteId: string): NotesSaveLaneState {
    return {
      baseUpdatedAt: bases[noteId],
      baseContent: baseContents[noteId],
      unconfirmed: [...unconfirmedOf(unconfirmed, noteId)],
      busy: lanes.has(noteId),
    }
  }

  return {
    /** 内容保存（防抖到期/失焦/Ctrl+S/flushAll/冲突裁决共用）：车道忙即登记 trailing */
    flush: (noteId: string): Promise<NotesSaveOutcome> => enqueue(noteId, { flush: true }),
    /** 改名（携正文与基准的一发 PUT；车道忙即挂到在途链之后，与待补发的内容保存
     *  合并为一发——同窗只落一次 PUT，标题保留到补发轮） */
    rename: (noteId: string, title: string): Promise<NotesSaveOutcome> =>
      enqueue(noteId, { flush: false, renameTitle: title }),
    isBusy,
    forget,
    state,
  }
}

export type NotesSaveLane = ReturnType<typeof createNotesSaveLane>
