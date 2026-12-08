import { describe, it, expect, vi, beforeEach } from 'vitest'
import {
  classifyNotesConflict, clearUnconfirmed, createNotesSaveLane, notesConflictPayload, pushUnconfirmed, unconfirmedOf,
  NOTES_CONFLICT_SELF_HEAL_MAX, NOTES_UNCONFIRMED_RING_MAX,
  type NotesSaveBody, type NotesUnconfirmedRing,
} from '@/composables/useNotesSaveLane'
import type { NoteSaveState } from '@/composables/useNotesConflicts'

/**
 * 笔记保存串行车道 + 409 自冲突自愈（P-20261205-1）：useNotesSaveLane 的直测——
 * 409 分类纯函数矩阵、未确认发送环、per-note 车道的 trailing 收敛/自愈重试/真冲突
 * 丢弃 trailing/令牌过期/forget 清理。引擎装配面（applySaved/handleConflict 收口、
 * A~E 六场景）在 useNotesMulti.test.ts。
 */

const conflictErr = (currentContent: string, currentUpdatedAt = '2026-11-07T12:00:00Z', extra: Record<string, unknown> = {}) =>
  ({ status: 409, data: { code: 'notes.conflict', currentContent, currentUpdatedAt, ...extra } })

describe('classifyNotesConflict 纯函数矩阵', () => {
  it('self-echo：服务端当前正文 ∈ 本窗未确认发送环', () => {
    expect(classifyNotesConflict({ currentContent: 'X', unconfirmed: ['X'], baseContent: 'base' })).toBe('self-echo')
    expect(classifyNotesConflict({ currentContent: 'X', unconfirmed: ['a', 'X', 'b'], baseContent: 'base' })).toBe('self-echo')
  })

  it('metadata-only：服务端当前正文 === 基准时刻的服务端正文（祖先正文）', () => {
    expect(classifyNotesConflict({ currentContent: 'base', unconfirmed: ['local'], baseContent: 'base' })).toBe('metadata-only')
  })

  it('同时命中两态取 self-echo（先判本窗回声——本窗自己写回同值亦属自冲突）', () => {
    expect(classifyNotesConflict({ currentContent: 'base', unconfirmed: ['base'], baseContent: 'base' })).toBe('self-echo')
  })

  it('true-conflict：既非本窗某一发、也非祖先正文——异内容替换绝不静默覆盖', () => {
    expect(classifyNotesConflict({ currentContent: 'other', unconfirmed: ['local'], baseContent: 'base' })).toBe('true-conflict')
    expect(classifyNotesConflict({ currentContent: 'other', unconfirmed: [], baseContent: undefined })).toBe('true-conflict')
  })

  it('祖先正文未知（undefined）只认 self-echo——无凭据不放宽', () => {
    expect(classifyNotesConflict({ currentContent: '', unconfirmed: [], baseContent: undefined })).toBe('true-conflict')
    expect(classifyNotesConflict({ currentContent: '', unconfirmed: [''], baseContent: undefined })).toBe('self-echo')
  })

  it('空串是合法正文：空篇基准 + 服务端仍空 = metadata-only', () => {
    expect(classifyNotesConflict({ currentContent: '', unconfirmed: ['x'], baseContent: '' })).toBe('metadata-only')
  })
})

describe('notesConflictPayload 双形态归一', () => {
  it('AppError 形态（status/data 平铺——真实链路）', () => {
    expect(notesConflictPayload(conflictErr('srv', '2026-11-07T12:00:00Z', { currentTags: ['t'] })))
      .toEqual({ currentContent: 'srv', currentUpdatedAt: '2026-11-07T12:00:00Z', currentTags: ['t'], hasContent: true })
  })

  it('axios 原形（response.status/response.data——单测桩形态）', () => {
    expect(notesConflictPayload({ response: { status: 409, data: { code: 'notes.conflict', currentContent: 'srv' } } }))
      .toEqual({ currentContent: 'srv', currentUpdatedAt: '', currentTags: undefined, hasContent: true })
  })

  it('非 409 / 非 notes.conflict / 空值一律 null', () => {
    expect(notesConflictPayload(new Error('boom'))).toBeNull()
    expect(notesConflictPayload({ status: 500, data: { code: 'notes.conflict' } })).toBeNull()
    expect(notesConflictPayload({ status: 409, data: { code: 'files.conflict' } })).toBeNull()
    expect(notesConflictPayload(undefined)).toBeNull()
  })

  it('载荷缺 currentContent：hasContent=false（空串兜底只够冲突条，自愈分类无凭据）', () => {
    const p = notesConflictPayload({ status: 409, data: { code: 'notes.conflict', currentUpdatedAt: '2026-11-07T12:00:00Z' } })
    expect(p).toEqual({ currentContent: '', currentUpdatedAt: '2026-11-07T12:00:00Z', currentTags: undefined, hasContent: false })
  })
})

describe('未确认发送环', () => {
  const ring: NotesUnconfirmedRing = new Map()

  beforeEach(() => ring.clear())

  it('发送序登记、整环清空、只读快照', () => {
    pushUnconfirmed(ring, 'n1', 'a')
    pushUnconfirmed(ring, 'n1', 'b')
    expect([...unconfirmedOf(ring, 'n1')]).toEqual(['a', 'b'])
    expect(unconfirmedOf(ring, 'n2')).toEqual([])
    clearUnconfirmed(ring, 'n1')
    expect(unconfirmedOf(ring, 'n1')).toEqual([])
    expect(ring.has('n1')).toBe(false) // 条目整删而非留空数组（篇移除后不占键）
  })

  it('封顶淘汰最旧（连续失败每发登记一条——无界增长防线）', () => {
    for (let i = 0; i < NOTES_UNCONFIRMED_RING_MAX + 3; i++) pushUnconfirmed(ring, 'n1', `c${i}`)
    expect(unconfirmedOf(ring, 'n1').length).toBe(NOTES_UNCONFIRMED_RING_MAX)
    expect([...unconfirmedOf(ring, 'n1')]).toEqual(['c3', 'c4', 'c5', 'c6']) // 最旧的 c0~c2 淘汰
  })
})

// ══════════ 车道（直测 deps：收口回调按引擎语义最小模拟）═══════════

interface SavedData { id: string; title: string; updatedAt: string; size?: number; tags?: string[] }
type SendResult = { data: SavedData }

function makeHarness() {
  const contents: Record<string, string> = {}
  const tagsDirty: Record<string, boolean> = {}
  const tags: Record<string, string[]> = {}
  const deps = {
    saveStates: {} as Record<string, NoteSaveState>,
    saveTokens: new Map<string, number>(),
    bases: {} as Record<string, string>,
    baseContents: {} as Record<string, string>,
    unconfirmed: new Map<string, string[]>() as NotesUnconfirmedRing,
    buildBody: vi.fn((noteId: string, opts: { title?: string }): NotesSaveBody => ({
      content: contents[noteId] ?? '',
      ...(opts.title !== undefined ? { title: opts.title } : {}),
      ...(tagsDirty[noteId] ? { tags: tags[noteId] ?? [] } : {}),
      baseUpdatedAt: deps.bases[noteId],
    })),
    send: vi.fn<(noteId: string, body: NotesSaveBody) => Promise<SendResult>>(),
    // 引擎 applySaved 的最小语义：基准与祖先正文成对推进、保存期间又有输入则保持
  // dirty（下一轮防抖/trailing 继续）否则落 idle、整环清空
    onSaved: vi.fn((noteId: string, data: SavedData, ctx: { tagsSynced: boolean; sentContent: string }) => {
      deps.bases[noteId] = data.updatedAt
      deps.baseContents[noteId] = ctx.sentContent
      deps.saveStates[noteId] = deps.saveStates[noteId] === 'dirty' ? 'dirty' : 'idle'
      clearUnconfirmed(deps.unconfirmed, noteId)
    }),
    onConflict: vi.fn((noteId: string) => { deps.saveStates[noteId] = 'error' }),
    onFailed: vi.fn((noteId: string) => { deps.saveStates[noteId] = 'error' }),
    // 409 第三判（P-20261205-2）：缺省 null = 不可合并（各用例按需覆盖返回值）；
    // 合并写回 contents 的引擎侧语义由引擎装配面测试覆盖，这里只认分流结局
    tryAutoMerge: vi.fn<(noteId: string, payload: unknown) => 'merged' | 'held' | null>(() => null),
  }
  const lane = createNotesSaveLane(deps)
  /** 装一篇：基准 B0/祖先正文 base/本地正文 local */
  function seed(noteId: string, local: string, st: NoteSaveState = 'dirty') {
    contents[noteId] = local
    deps.bases[noteId] = 'B0'
    deps.baseContents[noteId] = 'base'
    deps.saveStates[noteId] = st
  }
  /** 挂起的一发：返回放行句柄（模拟 PUT 在途）。句柄方法是转发闭包——实现体在
   *  send 被调用那一刻才运行，直接返回 { resolve, reject } 会捕获到未赋值的句柄 */
  function pendSend() {
    let resolve!: (v: SendResult) => void
    let reject!: (e: unknown) => void
    deps.send.mockImplementationOnce(() => new Promise((res, rej) => { resolve = res; reject = rej }))
    return { resolve: (v: SendResult) => resolve(v), reject: (e: unknown) => reject(e) }
  }
  const ok = (body: NotesSaveBody, updatedAt = 'B1'): SendResult =>
    ({ data: { id: 'n1', title: body.title ?? '', updatedAt, size: body.content.length } })
  /** 模拟引擎 edit()：改写本地正文并置 dirty + 排新防抖（定时器面不在本测——
   *  车道只看保存态；直接改 contents 不置 dirty 等于绕过 edit，trailing 起点复查
   *  会如实判 noop） */
  function type(noteId: string, content: string) {
    contents[noteId] = content
    deps.saveStates[noteId] = 'dirty'
  }
  return { lane, deps, contents, tagsDirty, tags, seed, type, pendSend, ok }
}

const tick = () => new Promise<void>(res => setTimeout(res, 0))

describe('createNotesSaveLane', () => {
  let h: ReturnType<typeof makeHarness>
  beforeEach(() => { h = makeHarness() })

  it('车道空闲：flush 即发一发——状态 saving、成功收口携 sentContent 与 tagsSynced、令牌递增', async () => {
    h.seed('n1', 'local')
    h.deps.send.mockResolvedValueOnce(h.ok({ content: 'local' }))
    const p = h.lane.flush('n1')
    expect(h.deps.send).toHaveBeenCalledTimes(1)
    expect(h.deps.send.mock.calls[0]?.[1]).toEqual({ content: 'local', baseUpdatedAt: 'B0' })
    expect(h.deps.saveStates['n1']).toBe('saving')
    expect(await p).toBe('saved')
    expect(h.deps.onSaved)
      .toHaveBeenCalledWith('n1', { id: 'n1', title: '', updatedAt: 'B1', size: 5 }, { tagsSynced: false, sentContent: 'local' })
    expect(h.deps.saveTokens.get('n1')).toBe(1)
    expect(h.lane.isBusy('n1')).toBe(false)
  })

  it('起点复查：状态非 dirty/error（无挂起修改）→ noop 零请求零改写', async () => {
    h.seed('n1', 'local', 'idle')
    expect(await h.lane.flush('n1')).toBe('noop')
    expect(h.deps.send).not.toHaveBeenCalled()
    expect(h.deps.saveStates['n1']).toBe('idle')
  })

  it('车道忙：flush 不发第二发——登记 trailing；在途收口后只补发一发且携已刷新基准，多次登记共享同一结算', async () => {
    h.seed('n1', 'v1')
    const first = h.pendSend()
    h.deps.send.mockResolvedValueOnce(h.ok({ content: 'v2' }, 'B2')) // trailing 那一发的成功值
    const p1 = h.lane.flush('n1')
    expect(h.deps.send).toHaveBeenCalledTimes(1)
    // 在途期间三次触发（防抖到期/失焦/Ctrl+S）：全部落 trailing，零新请求
    h.type('n1', 'v2')
    const p2 = h.lane.flush('n1')
    const p3 = h.lane.flush('n1')
    const p4 = h.lane.flush('n1')
    expect(p2).toBe(p3) // 同一 trailing 槽共享结算 promise
    expect(p2).toBe(p4)
    await tick()
    expect(h.deps.send).toHaveBeenCalledTimes(1)
    expect(h.lane.isBusy('n1')).toBe(true)
    let trailingSettled = false
    void p2.then(() => { trailingSettled = true })
    await tick()
    expect(trailingSettled).toBe(false) // 等待语义：在途未收口不 resolve

    first.resolve(h.ok({ content: 'v1' })) // 基准刷新到 B1
    expect(await p1).toBe('saved')
    // 在途一结束立即补发——唯一一发，携刷新后的基准与本地最新正文
    expect(h.deps.send).toHaveBeenCalledTimes(2)
    expect(h.deps.send.mock.calls[1]?.[1]).toEqual({ content: 'v2', baseUpdatedAt: 'B1' })
    expect(await p2).toBe('saved')
    expect(await p4).toBe('saved')
    expect(h.lane.isBusy('n1')).toBe(false)
  })

  it('trailing 起点复查：在途那发已带走修改（状态已 idle）→ noop 零请求', async () => {
    h.seed('n1', 'v1')
    const first = h.pendSend()
    const p1 = h.lane.flush('n1')
    const p2 = h.lane.flush('n1') // 在途期间 blur/Ctrl+S：无新输入
    first.resolve(h.ok({ content: 'v1' }))
    expect(await p1).toBe('saved')
    expect(await p2).toBe('noop')
    expect(h.deps.send).toHaveBeenCalledTimes(1)
    expect(h.lane.isBusy('n1')).toBe(false)
  })

  it('在途失败不阻断 trailing：失败收口（error 态）后照常补发', async () => {
    h.seed('n1', 'v1')
    const first = h.pendSend()
    h.deps.send.mockResolvedValueOnce(h.ok({ content: 'v2' }, 'B2'))
    const p1 = h.lane.flush('n1')
    h.type('n1', 'v2')
    const p2 = h.lane.flush('n1')
    first.reject(new Error('network down'))
    expect(await p1).toBe('failed')
    expect(h.deps.onFailed).toHaveBeenCalledWith('n1', expect.any(Error), { rename: false })
    expect(await p2).toBe('saved')
    expect(h.deps.send).toHaveBeenCalledTimes(2)
  })

  it('改名与防抖在途并发：并入同一 trailing 槽，补发一发同时携最新正文与标题', async () => {
    h.seed('n1', 'v1')
    const first = h.pendSend()
    h.deps.send.mockResolvedValueOnce(h.ok({ content: 'v2', title: '新标题' }, 'B2'))
    const p1 = h.lane.flush('n1')
    h.type('n1', 'v2')
    const pFlush = h.lane.flush('n1')
    const pRename = h.lane.rename('n1', '新标题')
    first.resolve(h.ok({ content: 'v1' }))
    expect(await p1).toBe('saved')
    expect(h.deps.send).toHaveBeenCalledTimes(2)
    expect(h.deps.send.mock.calls[1]?.[1]).toEqual({ content: 'v2', title: '新标题', baseUpdatedAt: 'B1' })
    expect(await pFlush).toBe('saved')
    expect(await pRename).toBe('saved')
  })

  it('改名不受保存态门控：idle 篇照发；在途期间再改名只留最新标题', async () => {
    h.seed('n1', 'local', 'idle')
    const first = h.pendSend()
    h.deps.send.mockResolvedValueOnce(h.ok({ content: 'local', title: '标题二' }, 'B2'))
    const p1 = h.lane.rename('n1', '标题一')
    const p2 = h.lane.rename('n1', '标题二')
    expect(h.deps.send.mock.calls[0]?.[1]).toEqual({ content: 'local', title: '标题一', baseUpdatedAt: 'B0' })
    first.resolve(h.ok({ content: 'local', title: '标题一' }))
    expect(await p1).toBe('saved')
    expect(h.deps.send.mock.calls[1]?.[1]).toEqual({ content: 'local', title: '标题二', baseUpdatedAt: 'B1' })
    expect(await p2).toBe('saved')
  })

  it('改名失败：onFailed 携 rename=true（失败文案走改名语义），结局 failed', async () => {
    h.seed('n1', 'local', 'idle')
    h.deps.send.mockRejectedValueOnce(new Error('boom'))
    expect(await h.lane.rename('n1', '新标题')).not.toBe('saved')
    expect(h.deps.onFailed).toHaveBeenCalledWith('n1', expect.any(Error), { rename: true })
  })

  it('自愈·self-echo：409 服务端=本窗某一发 → 静默重基重试；重试期间 saving、零冲突收口', async () => {
    h.seed('n1', 'v1')
    let stateDuringHeal = ''
    let ringDuringHeal: readonly string[] = []
    h.deps.send
      .mockRejectedValueOnce(conflictErr('v1', 'B1')) // 服务端就是本窗这一发（响应丢失后重试撞上自己）
      .mockImplementationOnce(async () => {
        stateDuringHeal = h.deps.saveStates['n1'] ?? ''
        ringDuringHeal = unconfirmedOf(h.deps.unconfirmed, 'n1')
        return h.ok({ content: 'v1' }, 'B2')
      })
    expect(await h.lane.flush('n1')).toBe('saved')
    expect(h.deps.send).toHaveBeenCalledTimes(2)
    expect(h.deps.send.mock.calls[1]?.[1]).toEqual({ content: 'v1', baseUpdatedAt: 'B1' }) // 重基后携服务端现状
    expect(stateDuringHeal).toBe('saving')
    expect([...ringDuringHeal]).toEqual(['v1', 'v1']) // 响应未确认前两发都在环里
    expect(h.deps.onConflict).not.toHaveBeenCalled()
    expect(h.deps.onFailed).not.toHaveBeenCalled()
    // 评审必改②：成功即整环清空；祖先正文按请求正文快照落地
    expect([...unconfirmedOf(h.deps.unconfirmed, 'n1')]).toEqual([])
    expect(h.deps.baseContents['n1']).toBe('v1')
    expect(h.deps.bases['n1']).toBe('B2')
  })

  it('自愈·metadata-only：服务端正文=祖先正文（仅元数据被推进）→ 重基重试', async () => {
    h.seed('n1', 'local')
    h.deps.send
      .mockRejectedValueOnce(conflictErr('base', 'B1'))
      .mockResolvedValueOnce(h.ok({ content: 'local' }, 'B2'))
    expect(await h.lane.flush('n1')).toBe('saved')
    expect(h.deps.send.mock.calls[1]?.[1]).toEqual({ content: 'local', baseUpdatedAt: 'B1' })
    expect(h.deps.bases['n1']).toBe('B2')
    expect(h.deps.baseContents['n1']).toBe('local')
    expect(h.deps.onConflict).not.toHaveBeenCalled()
  })

  it('自愈上限：首发之外至多再补 2 轮，仍假冲突回落真冲突收口', async () => {
    h.seed('n1', 'v1')
    h.deps.send.mockRejectedValue(conflictErr('v1', 'B1')) // 服务端持续回「就是你那一发」却从不收
    expect(await h.lane.flush('n1')).toBe('conflict')
    expect(h.deps.send).toHaveBeenCalledTimes(1 + NOTES_CONFLICT_SELF_HEAL_MAX)
    expect(h.deps.onConflict).toHaveBeenCalledTimes(1)
  })

  it('真冲突：onConflict 一次、已登记 trailing 被丢弃（零补发）、结局 conflict、车道释放', async () => {
    h.seed('n1', 'v1')
    const first = h.pendSend()
    const p1 = h.lane.flush('n1')
    h.type('n1', 'v2')
    const p2 = h.lane.flush('n1') // 在途期间续写+失焦：trailing 已登记
    first.reject(conflictErr('other-device', 'B1'))
    expect(await p1).toBe('conflict')
    expect(await p2).toBe('conflict') // 评审必改⑤：真冲突后 trailing 不自动重试
    expect(h.deps.send).toHaveBeenCalledTimes(1)
    expect(h.deps.onConflict).toHaveBeenCalledTimes(1)
    expect(h.deps.saveStates['n1']).toBe('error')
    expect(h.lane.isBusy('n1')).toBe(false)
  })

  it('载荷不可重基（缺 currentUpdatedAt）不进自愈——直接真冲突', async () => {
    h.seed('n1', 'v1')
    h.deps.send.mockRejectedValueOnce(conflictErr('v1', '')) // self-echo 但无时间戳可重基
    expect(await h.lane.flush('n1')).toBe('conflict')
    expect(h.deps.send).toHaveBeenCalledTimes(1)
  })

  it('令牌过期（裁决动作接管）：在途响应不落地——outcome=stale，收口回调零调用、状态不被改写', async () => {
    h.seed('n1', 'v1')
    const first = h.pendSend()
    const p1 = h.lane.flush('n1')
    h.deps.saveStates['n1'] = 'idle' // 「用我的覆盖」已接管并落定 idle
    h.deps.saveTokens.set('n1', 99) // bumpSaveToken
    first.reject(conflictErr('other-device', 'B1'))
    expect(await p1).toBe('stale')
    expect(h.deps.onConflict).not.toHaveBeenCalled()
    expect(h.deps.onSaved).not.toHaveBeenCalled()
    expect(h.deps.onFailed).not.toHaveBeenCalled()
    expect(h.deps.saveStates['n1']).toBe('idle')
  })

  it('forget：丢弃 trailing（noop 结算）、清未确认发送环、在途响应作废', async () => {
    h.seed('n1', 'v1')
    const first = h.pendSend()
    const p1 = h.lane.flush('n1')
    const p2 = h.lane.flush('n1')
    expect([...unconfirmedOf(h.deps.unconfirmed, 'n1')]).toEqual(['v1'])
    h.lane.forget('n1')
    expect(await p2).toBe('noop')
    expect([...unconfirmedOf(h.deps.unconfirmed, 'n1')]).toEqual([])
    first.resolve(h.ok({ content: 'v1' }))
    expect(await p1).toBe('stale') // 篇已移除：迟到响应不回写
  })
})

// ══════════ 409 第三判：严格尾追加三方合并（P-20261205-2）═══════════

describe('createNotesSaveLane 第三判（tryAutoMerge）', () => {
  let h: ReturnType<typeof makeHarness>
  beforeEach(() => { h = makeHarness() })

  it('合并非 null：真冲突分流到 tryAutoMerge（载荷两字段齐备才问）、当轮重试携合并正文与新基准', async () => {
    h.seed('n1', 'v1')
    h.deps.tryAutoMerge.mockImplementationOnce((_noteId, payload) => {
      // 引擎闭包的等价动作（契约：闭包写回 contents 并成对重基；「已自动合并」
      // info 提示也在闭包内，引擎装配面测试覆盖）
      h.contents['n1'] = 'v1\n\nsrv 节'
      h.deps.bases['n1'] = (payload as { currentUpdatedAt: string }).currentUpdatedAt
      expect(payload).toMatchObject({ currentContent: 'base\n\nsrv 节', currentUpdatedAt: 'B1' })
      return 'merged'
    })
    h.deps.send
      .mockRejectedValueOnce(conflictErr('base\n\nsrv 节', 'B1')) // 外部在祖先正文上尾追加节
      .mockResolvedValueOnce(h.ok({ content: 'v1\n\nsrv 节' }, 'B2'))
    expect(await h.lane.flush('n1')).toBe('saved')
    expect(h.deps.send).toHaveBeenCalledTimes(2)
    expect(h.deps.send.mock.calls[1]?.[1]).toEqual({ content: 'v1\n\nsrv 节', baseUpdatedAt: 'B1' })
    expect(h.deps.onSaved).toHaveBeenCalledWith('n1', expect.objectContaining({ updatedAt: 'B2' }),
      { tagsSynced: false, sentContent: 'v1\n\nsrv 节' })
    expect(h.deps.onConflict).not.toHaveBeenCalled()
    expect(h.deps.onFailed).not.toHaveBeenCalled()
  })

  it('合并返回 null（外部删除/替换/中段插入）：回落冲突条，不重试', async () => {
    h.seed('n1', 'v1')
    h.deps.send.mockRejectedValueOnce(conflictErr('replaced by other device', 'B1'))
    expect(await h.lane.flush('n1')).toBe('conflict')
    expect(h.deps.tryAutoMerge).toHaveBeenCalledTimes(1)
    expect(h.deps.send).toHaveBeenCalledTimes(1)
    expect(h.deps.onConflict).toHaveBeenCalledTimes(1)
    expect(h.deps.saveStates['n1']).toBe('error')
  })

  it('held（IME 合成期暂缓落面）：零补发零冲突条收尾，已登记 trailing 同步结算 held', async () => {
    h.seed('n1', 'v1')
    const first = h.pendSend()
    const p1 = h.lane.flush('n1')
    h.type('n1', 'v1 续写')
    const p2 = h.lane.flush('n1') // 在途期间续写+失焦：trailing 已登记
    h.deps.tryAutoMerge.mockImplementationOnce(() => 'held')
    first.reject(conflictErr('base\n\nsrv 节', 'B1'))
    expect(await p1).toBe('held')
    expect(await p2).toBe('held') // trailing 共享结算：不悬挂失焦等待者
    expect(h.deps.send).toHaveBeenCalledTimes(1) // 零补发
    expect(h.deps.onConflict).not.toHaveBeenCalled()
    expect(h.lane.isBusy('n1')).toBe(false) // 车道已释放（续存走新链）
  })

  it('轮数上限共用：合并轮之后仍 409（每轮都「可合并」）→ 首发外至多 2 轮回落冲突条', async () => {
    h.seed('n1', 'v1')
    h.deps.tryAutoMerge.mockImplementation(() => 'merged')
    h.deps.send.mockRejectedValue(conflictErr('base\n\nsrv 节', 'B1'))
    expect(await h.lane.flush('n1')).toBe('conflict')
    expect(h.deps.send).toHaveBeenCalledTimes(1 + NOTES_CONFLICT_SELF_HEAL_MAX)
    expect(h.deps.tryAutoMerge).toHaveBeenCalledTimes(NOTES_CONFLICT_SELF_HEAL_MAX)
    expect(h.deps.onConflict).toHaveBeenCalledTimes(1)
  })

  it('第三判只在真冲突且载荷可重基时询问：self-echo/metadata-only 走既有自愈，缺字段不问', async () => {
    h.seed('n1', 'v1')
    // self-echo（假冲突）不进第三判
    h.deps.send
      .mockRejectedValueOnce(conflictErr('v1', 'B1'))
      .mockResolvedValueOnce(h.ok({ content: 'v1' }, 'B2'))
    expect(await h.lane.flush('n1')).toBe('saved')
    expect(h.deps.tryAutoMerge).not.toHaveBeenCalled()
    // 真冲突但缺 currentUpdatedAt（不可重基，重试只会 400）不进第三判
    h.seed('n1', 'v1')
    h.deps.send.mockRejectedValueOnce(conflictErr('other', ''))
    expect(await h.lane.flush('n1')).toBe('conflict')
    expect(h.deps.tryAutoMerge).not.toHaveBeenCalled()
  })

  it('tryAutoMerge 未注入（直测桩缺省形态）：真冲突原样挂条——行为与 P-20261205-1 全等', async () => {
    const h2 = makeHarness()
    delete (h2.deps as Partial<typeof h2.deps>).tryAutoMerge
    h2.seed('n1', 'v1')
    h2.deps.send.mockRejectedValueOnce(conflictErr('base\n\nsrv 节', 'B1'))
    expect(await h2.lane.flush('n1')).toBe('conflict')
    expect(h2.deps.onConflict).toHaveBeenCalledTimes(1)
  })
})
