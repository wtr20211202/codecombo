import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

// naive-ui / vue-i18n 走一站式 mock 工厂（P-20261007-5）：message 记录器 + t=key 直通
vi.mock('naive-ui', async (importOriginal) =>
  (await import('@/__tests__/mocks/naiveRuntime')).mockNaiveUi(await importOriginal()),
)
vi.mock('vue-i18n', async (importOriginal) =>
  (await import('@/__tests__/mocks/naiveRuntime')).mockVueI18n(await importOriginal()),
)

// 引擎自处置 toast 的去重窗口（toastDedupe）是模块级全局态且无复位口——包成可控桩：
// 默认放行（断言「toast 已弹」不受前序用例 5s 窗口连坐），去重接线由专门用例按次
// 放行/拦截；窗口算法本体在 utils/toastDedupe.test.ts
vi.mock('@/utils/toastDedupe', () => ({ shouldShowToast: vi.fn(() => true) }))

import {
  useNotesMulti, resetNotesEngines, NOTES_SAVE_DEBOUNCE_MS,
} from '@/composables/useNotesMulti'
import { shouldShowToast } from '@/utils/toastDedupe'
import { messageMock, resetNaiveRuntimeMocks } from '@/__tests__/mocks/naiveRuntime'

/**
 * 保存串行车道与 409 自冲突自愈（P-20261205-1）的引擎装配面：useNotesMulti 接入
 * useNotesSaveLane 后的 A~E 六场景（提案复现取证逐条改判「零冲突、PUT 序列携新
 * 基准、末态 idle」）+ 等待语义 + 改名合并 + 自愈上限 + 真冲突丢弃 trailing +
 * 成功落盘清同篇冲突条 + toast 去重 + 篇移除清理。车道本体直测在
 * useNotesSaveLane.test.ts；引擎行为面既有覆盖在 useNotesMulti.test.ts（原样不动）。
 */

// 笔记库 API 桩（单库：唯一 /api/notes 族）
const { listMock, getMock, createMock, saveMock, removeMock, restoreMock, purgeMock, originState } = vi.hoisted(() => ({
  listMock: vi.fn<(params?: { trash?: boolean; tag?: string }) => Promise<{ data?: Array<{ id: string; title: string; updatedAt: string; size: number; tags?: string[] }> }>>(),
  getMock: vi.fn<(noteId: string) => Promise<{ data: { id: string; title: string; content: string; createdAt: string; updatedAt: string; tags?: string[] } }>>(),
  createMock: vi.fn<(body: { title?: string; content?: string; tags?: string[] }) => Promise<{ data: { id: string; title: string; content: string; createdAt: string; updatedAt: string; tags?: string[] } }>>(),
  saveMock: vi.fn<(noteId: string, body: { content: string; title?: string; tags?: string[]; baseUpdatedAt?: string }) => Promise<{ data: { id: string; title: string; content: string; updatedAt: string; size: number; tags?: string[] } }>>(),
  removeMock: vi.fn<(noteId: string) => Promise<{ message: string }>>(),
  restoreMock: vi.fn<(noteId: string) => Promise<{ message: string }>>(),
  purgeMock: vi.fn<(noteId: string) => Promise<{ message: string }>>(),
  originState: { nonce: 'win-a' },
}))

vi.mock('@/api/client', () => ({
  DEFAULT_NOTE_ID: 'default',
  GLOBAL_NOTES_SCOPE: '_global',
  notesGlobalApi: {
    list: listMock,
    get: getMock,
    create: createMock,
    save: saveMock,
    remove: removeMock,
    restore: restoreMock,
    purge: purgeMock,
  },
  notesSaveUrl: (noteId: string) => `/api/notes/${noteId}`,
  notesOriginNonce: () => originState.nonce,
  resetNotesOriginNonceForTest: () => { originState.nonce = 'win-a' },
}))

const messageError = messageMock.error

const NOW = '2026-11-07T10:00:00.000Z'
const B1 = '2026-11-07T11:00:01.000Z'
const B2 = '2026-11-07T11:00:02.000Z'

type SaveBody = { content: string; title?: string; tags?: string[]; baseUpdatedAt?: string }
type SaveRes = { data: { id: string; title: string; content: string; updatedAt: string; size: number } }

function meta(id: string, title: string, updatedAt = NOW) {
  return { id, title, updatedAt, size: 10 }
}

function full(id: string, title: string, content: string, updatedAt = NOW) {
  return { id, title, content, createdAt: NOW, updatedAt }
}

async function setup(): Promise<ReturnType<typeof useNotesMulti>> {
  const notes = useNotesMulti()
  await notes.loadList()
  return notes
}

beforeEach(() => {
  resetNaiveRuntimeMocks()
  resetNotesEngines() // 单例引擎隔离：每用例全新状态机
  vi.clearAllMocks()
  vi.mocked(shouldShowToast).mockReset() // 还原默认「放行」（清前序用例的按次拦截队列）
  vi.useFakeTimers()
  setActivePinia(createPinia())
  originState.nonce = 'win-a'
  listMock.mockResolvedValue({ data: [
    { ...meta('n2', 'B', '2026-11-07T10:00:00Z'), tags: ['交接'] },
    meta('n1', 'A', '2026-11-07T09:00:00Z'),
  ] })
  getMock.mockImplementation((noteId: string) =>
    Promise.resolve({ data: { ...full(noteId, noteId === 'n1' ? 'A' : 'B', `content of ${noteId}`), tags: noteId === 'n2' ? ['交接'] : [] } }))
  createMock.mockResolvedValue({ data: full('n-new', '', '') })
  removeMock.mockResolvedValue({ message: 'ok' })
  restoreMock.mockResolvedValue({ message: 'ok' })
  purgeMock.mockResolvedValue({ message: 'ok' })
  // 保存桩缺省实现：恒成功（updatedAt 固定 11:00:00Z）——各用例按需以
  // mockImplementation/Once 覆盖（忠实桩/时延/挂起/失败）
  saveMock.mockImplementation((noteId: string, body: { content: string; tags?: string[] }) =>
    Promise.resolve({ data: { id: noteId, title: '', content: body.content, updatedAt: '2026-11-07T11:00:00Z', size: body.content.length } }))
})

/** 服务端忠实桩：复刻 server/store/notesmulti.go Update 语义——baseUpdatedAt 非空且
 *  ≠ 当前 updatedAt → 409 notes.conflict 携三字段快照；否则全量覆盖，且**任何写**
 *  （含仅改标题/标签的元数据写）都把 updatedAt 推进（假冲突的来源） */
function strictServer(noteId: string, content: string, updatedAt = NOW) {
  const srv = { content, title: '', updatedAt, tick: 0 }
  const next = () => {
    srv.tick += 1
    return new Date(Date.parse('2026-11-07T11:00:00.000Z') + srv.tick * 1000).toISOString()
  }
  /** PUT 到达服务端：按请求基准严格校验（AppError 形态 409——真实链路） */
  const arrive = (body: SaveBody): Promise<SaveRes> => {
    if (body.baseUpdatedAt !== undefined && body.baseUpdatedAt !== srv.updatedAt) {
      return Promise.reject({
        status: 409,
        data: { code: 'notes.conflict', currentContent: srv.content, currentUpdatedAt: srv.updatedAt },
      })
    }
    srv.content = body.content
    if (body.title !== undefined) srv.title = body.title
    srv.updatedAt = next()
    return Promise.resolve({
      data: { id: noteId, title: srv.title, content: body.content, updatedAt: srv.updatedAt, size: body.content.length },
    })
  }
  /** 他端直写（不经引擎）：正文/标题 + updatedAt 推进 */
  const externalWrite = (content: string, title?: string) => {
    srv.content = content
    if (title !== undefined) srv.title = title
    srv.updatedAt = next()
  }
  return { srv, arrive, externalWrite }
}

/** 带时延的到达：PUT 发出后 delayMs 才到服务端（模拟慢链路/远程隧道） */
function delayed(server: ReturnType<typeof strictServer>, delayMs: number) {
  return (_id: string, body: SaveBody) =>
    new Promise<SaveRes>((res, rej) => { setTimeout(() => { void server.arrive(body).then(res, rej) }, delayMs) })
}

/** 挂起一发 PUT：返回放行/拒绝句柄（转发闭包——实现体在 send 被调用那刻才运行） */
function pendSave() {
  let resolve!: (v: SaveRes) => void
  let reject!: (e: unknown) => void
  saveMock.mockImplementationOnce(() => new Promise((res, rej) => { resolve = res; reject = rej }))
  return { resolve: (v: SaveRes) => resolve(v), reject: (e: unknown) => reject(e) }
}

const bodies = () => saveMock.mock.calls.map(c => c[1] as SaveBody)
const bases = () => bodies().map(b => b.baseUpdatedAt)

describe('保存串行车道与 409 自冲突自愈（P-20261205-1）', () => {
  it('A 防抖重叠（PUT 时延 2000ms > 防抖窗）：定时器在在途中到期不直发——在途收口后只补发一发且携新基准，零冲突', async () => {
    const notes = await setup()
    const server = strictServer('n2', 'content of n2')
    saveMock.mockImplementation(delayed(server, 2000))
    notes.edit('n2', 'v1')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS) // 防抖到期：PUT #1 发出（在途）
    expect(saveMock).toHaveBeenCalledTimes(1)
    expect(bodies()[0]).toEqual({ content: 'v1', baseUpdatedAt: NOW })
    expect(notes.saveStates['n2']).toBe('saving')

    notes.edit('n2', 'v2') // 保存途中续写
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS) // 新定时器在 PUT #1 在途中到期
    expect(saveMock).toHaveBeenCalledTimes(1) // 原实现在此发出携旧基准的第二发 → 必 409
    expect(notes.saveStates['n2']).toBe('dirty')
    expect(notes.saveLaneState('n2').busy).toBe(true)

    await vi.advanceTimersByTimeAsync(1200) // PUT #1 到达服务端（2000ms）
    expect(saveMock).toHaveBeenCalledTimes(2) // 在途一结束立即补发 trailing——唯一一发
    expect(bodies()[1]).toEqual({ content: 'v2', baseUpdatedAt: B1 }) // 已刷新基准
    expect(notes.conflict.value).toBeNull()
    await vi.advanceTimersByTimeAsync(2000)
    expect(notes.saveStates['n2']).toBe('idle')
    expect(server.srv.content).toBe('v2')
    expect(notes.saveLaneState('n2')).toEqual({ baseUpdatedAt: B2, baseContent: 'v2', unconfirmed: [], busy: false })
    expect(messageError).not.toHaveBeenCalled()
  })

  it('B 失焦重叠（PUT 时延 300ms）：在途中续写 + blur → 挂到在途链之后，第二发携新基准，零冲突', async () => {
    const notes = await setup()
    const server = strictServer('n2', 'content of n2')
    saveMock.mockImplementation(delayed(server, 300))
    notes.edit('n2', 'v1')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS) // PUT #1 在途
    notes.edit('n2', 'v2')
    void notes.flushSave('n2') // textarea @blur
    expect(saveMock).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(300) // PUT #1 到达 → 补发
    expect(saveMock).toHaveBeenCalledTimes(2)
    expect(bodies().map(b => [b.content, b.baseUpdatedAt])).toEqual([['v1', NOW], ['v2', B1]])
    await vi.advanceTimersByTimeAsync(300)
    expect(notes.saveStates['n2']).toBe('idle')
    expect(notes.conflict.value).toBeNull()
    expect(server.srv.content).toBe('v2')
  })

  it('B2 切后台（visibilitychange → flushAll）：在途中触发挂到在途链之后，allSettled 等到补发收口', async () => {
    const notes = await setup()
    const server = strictServer('n2', 'content of n2')
    saveMock.mockImplementation(delayed(server, 300))
    notes.edit('n2', 'v1')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS) // PUT #1 在途
    notes.edit('n2', 'v2')
    let allDone = false
    const all = notes.flushAll().then(() => { allDone = true })
    expect(saveMock).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(300) // PUT #1 到达 → 补发 PUT #2（在途）
    expect(saveMock).toHaveBeenCalledTimes(2)
    expect(allDone).toBe(false) // 「全部落盘」等待语义：补发未收口不 resolve
    await vi.advanceTimersByTimeAsync(300)
    await all
    expect(allDone).toBe(true)
    expect(bodies()[1]).toEqual({ content: 'v2', baseUpdatedAt: B1 })
    expect(notes.saveStates['n2']).toBe('idle')
    expect(notes.conflict.value).toBeNull()
  })

  it('C 对照（PUT 时延 100ms < 防抖窗）：在途先收口，下一发天然携新基准——零冲突', async () => {
    const notes = await setup()
    const server = strictServer('n2', 'content of n2')
    saveMock.mockImplementation(delayed(server, 100))
    notes.edit('n2', 'v1')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS + 100)
    expect(notes.saveStates['n2']).toBe('idle')
    expect(notes.bases['n2']).toBe(B1)
    notes.edit('n2', 'v2')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS + 100)
    expect(bodies().map(b => [b.content, b.baseUpdatedAt])).toEqual([['v1', NOW], ['v2', B1]])
    expect(notes.conflict.value).toBeNull()
    expect(notes.saveStates['n2']).toBe('idle')
  })

  it('D 响应丢失：PUT #1 服务端已落盘但响应被取消——重试携旧基准撞上自己那一发，静默重基重试，零冲突条', async () => {
    const notes = await setup()
    const server = strictServer('n2', 'content of n2')
    // PUT #1：服务端落盘成功，响应被全局 AbortController 取消（实例切换/连接重置同理）
    saveMock.mockImplementationOnce((_id, body) => {
      void server.arrive(body)
      return Promise.reject({ status: 0, message: 'request canceled' })
    })
    notes.edit('n2', 'X')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(notes.saveStates['n2']).toBe('error') // 响应未确认：如实落 error
    expect(notes.conflict.value).toBeNull()
    expect(notes.saveLaneState('n2').unconfirmed).toEqual(['X']) // 未确认发送环保留这一发

    // 用户续写 → 防抖重试（仍携旧基准）→ 409：服务端正文=本窗未确认的那一发
    saveMock.mockImplementation((_id, body) => server.arrive(body))
    notes.edit('n2', 'Y')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(bodies().map(b => [b.content, b.baseUpdatedAt])).toEqual([['X', NOW], ['Y', NOW], ['Y', B1]])
    expect(notes.conflict.value).toBeNull() // 原实现：冲突条里的「服务端版本」正是本窗刚存的 X
    expect(notes.saveStates['n2']).toBe('idle')
    expect(server.srv.content).toBe('Y')
    expect(notes.saveLaneState('n2')).toEqual({ baseUpdatedAt: B2, baseContent: 'Y', unconfirmed: [], busy: false })
  })

  it('E 仅元数据外部写：他端只改标题（正文逐字节未变、updatedAt 推进）——重基重试，零冲突条', async () => {
    const notes = await setup()
    const server = strictServer('n2', 'content of n2')
    server.externalWrite('content of n2', '他端改的标题')
    saveMock.mockImplementation((_id, body) => server.arrive(body))
    notes.edit('n2', 'local edit')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(bases()).toEqual([NOW, B1])
    expect(notes.conflict.value).toBeNull()
    expect(notes.saveStates['n2']).toBe('idle')
    expect(server.srv.content).toBe('local edit')
    // 标题真值随重试响应的清单回写可见（applySaved 清单 title 同步）
    expect(notes.notes.value.find(n => n.id === 'n2')?.title).toBe('他端改的标题')
  })

  it('等待语义：flushSave 的 promise 在在途 PUT 与 trailing 补发全部收口后才 resolve', async () => {
    const notes = await setup()
    const first = pendSave()
    notes.edit('n2', 'pending')
    const p1 = notes.flushSave('n2')
    let firstDone = false
    void p1.then(() => { firstDone = true })
    await flushPromises()
    expect(firstDone).toBe(false) // 在途未收口
    notes.edit('n2', 'pending v2')
    let secondDone = false
    const p2 = notes.flushSave('n2') // 车道忙：trailing
    void p2.then(() => { secondDone = true })
    const second = pendSave()
    first.resolve({ data: { id: 'n2', title: '', content: 'pending', updatedAt: B1, size: 7 } })
    await p1
    await flushPromises()
    expect(firstDone).toBe(true)
    expect(secondDone).toBe(false) // 补发在途
    second.resolve({ data: { id: 'n2', title: '', content: 'pending v2', updatedAt: B2, size: 10 } })
    await p2
    expect(secondDone).toBe(true)
    expect(notes.saveStates['n2']).toBe('idle')
  })

  it('renameNote 与防抖在途并发只发一发：改名并入 trailing，携标题与已刷新基准（原实现第二发携旧基准必 409）', async () => {
    const notes = await setup()
    const first = pendSave()
    notes.edit('n2', 'in-flight')
    const debounced = vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await vi.advanceTimersByTimeAsync(1) // 防抖到期：PUT #1 在途
    expect(notes.saveStates['n2']).toBe('saving')
    const renameP = notes.renameNote('n2', '新标题') // 车道忙：挂到在途链之后
    expect(saveMock).toHaveBeenCalledTimes(1)
    saveMock.mockResolvedValueOnce({ data: { id: 'n2', title: '新标题', content: 'in-flight', updatedAt: B2, size: 10 } })
    first.resolve({ data: { id: 'n2', title: '', content: 'in-flight', updatedAt: B1, size: 10 } })
    await debounced
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(2) // 只补发一发
    expect(bodies()[1]).toEqual({ content: 'in-flight', title: '新标题', baseUpdatedAt: B1 })
    expect(await renameP).toBe(true)
    expect(notes.notes.value.find(n => n.id === 'n2')?.title).toBe('新标题')
    expect(notes.saveStates['n2']).toBe('idle')
    expect(notes.conflict.value).toBeNull()
  })

  it('renameNote 遇 dirty 篇（防抖定时器未到）：改名 PUT 连带正文落盘，定时器到期零补发', async () => {
    const notes = await setup()
    notes.edit('n2', 'draft')
    saveMock.mockResolvedValueOnce({ data: { id: 'n2', title: 'T', content: 'draft', updatedAt: B1, size: 5 } })
    expect(await notes.renameNote('n2', 'T')).toBe(true)
    expect(saveMock).toHaveBeenCalledTimes(1)
    expect(bodies()[0]).toEqual({ content: 'draft', title: 'T', baseUpdatedAt: NOW })
    expect(notes.saveStates['n2']).toBe('idle') // 改名那发已带走正文（原实现保持 dirty 再存一遍）
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(1)
  })

  it('renameNote 的 409 走同一条自愈链且重试保留标题', async () => {
    const notes = await setup()
    const server = strictServer('n2', 'content of n2')
    server.externalWrite('content of n2', '他端标题') // 仅元数据被推进
    saveMock.mockImplementation((_id, body) => server.arrive(body))
    expect(await notes.renameNote('n2', '我的标题')).toBe(true)
    expect(bodies().map(b => [b.title, b.baseUpdatedAt])).toEqual([['我的标题', NOW], ['我的标题', B1]])
    expect(notes.conflict.value).toBeNull()
    expect(notes.saveStates['n2']).toBe('idle')
  })

  it('自愈两轮上限：服务端持续回「本窗那一发」却从不收——首发 + 2 轮后回落冲突条', async () => {
    const notes = await setup()
    saveMock.mockImplementation((_id, body) =>
      Promise.reject({ status: 409, data: { code: 'notes.conflict', currentContent: body.content, currentUpdatedAt: B1 } }))
    notes.edit('n2', 'loop')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(3)
    expect(notes.conflict.value).toEqual({ noteId: 'n2', currentContent: 'loop', currentUpdatedAt: B1 })
    expect(notes.saveStates['n2']).toBe('error')
  })

  it('真冲突〔异内容替换〕仍挂条、不弹 toast，且挂条后零 trailing 重试（评审必改⑤）', async () => {
    const notes = await setup()
    const server = strictServer('n2', 'content of n2')
    const first = pendSave()
    notes.edit('n2', 'mine')
    const debounced = vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await vi.advanceTimersByTimeAsync(1) // PUT #1 在途
    notes.edit('n2', 'mine v2')
    void notes.flushSave('n2') // 失焦：trailing 已登记
    saveMock.mockImplementation((_id, body) => server.arrive(body))
    first.reject({ status: 409, data: { code: 'notes.conflict', currentContent: 'other device', currentUpdatedAt: B1 } })
    await debounced
    await flushPromises()
    expect(notes.conflict.value).toEqual({ noteId: 'n2', currentContent: 'other device', currentUpdatedAt: B1 })
    expect(saveMock).toHaveBeenCalledTimes(1) // trailing 被丢弃：不发必 409 的补发
    expect(notes.saveStates['n2']).toBe('error')
    expect(notes.saveLaneState('n2').busy).toBe(false)
    expect(messageError).not.toHaveBeenCalled() // 真冲突由冲突条自处置
    await vi.advanceTimersByTimeAsync(5000)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(1) // 零自动重试——留待用户新输入或裁决
    expect(notes.conflict.value).not.toBeNull()
  })

  it('成功落盘清同篇冲突条（评审必改④）：挂条后重试经自愈成功 → 冲突条与 error 态一并化解', async () => {
    const notes = await setup()
    saveMock.mockRejectedValueOnce({
      status: 409,
      data: { code: 'notes.conflict', currentContent: 'srv edit', currentUpdatedAt: '2026-11-07T11:00:05.000Z' },
    })
    notes.edit('n2', 'mine')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(notes.conflict.value).not.toBeNull()
    expect(notes.saveStates['n2']).toBe('error')
    // 他端把正文改回基准时刻的内容（updatedAt 再推进）→ 用户续写触发重试：metadata-only
    const server = strictServer('n2', 'content of n2', '2026-11-07T11:00:09.000Z')
    saveMock.mockImplementation((_id, body) => server.arrive(body))
    notes.edit('n2', 'mine v2')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(notes.conflict.value).toBeNull()
    expect(notes.saveStates['n2']).toBe('idle')
    expect(server.srv.content).toBe('mine v2')
  })

  it('未确认发送环与祖先正文：成功即整环清空、祖先正文=请求正文快照（评审必改②）', async () => {
    const notes = await setup()
    expect(notes.saveLaneState('n2')).toEqual({ baseUpdatedAt: NOW, baseContent: 'content of n2', unconfirmed: [], busy: false })
    const pend = pendSave()
    notes.edit('n2', 'snapshot')
    const p = notes.flushSave('n2')
    await flushPromises()
    expect(notes.saveLaneState('n2')).toMatchObject({ unconfirmed: ['snapshot'], busy: true }) // 响应未确认：环里有这一发
    pend.resolve({ data: { id: 'n2', title: '', content: 'snapshot', updatedAt: B1, size: 8 } })
    await p
    expect(notes.saveLaneState('n2')).toEqual({ baseUpdatedAt: B1, baseContent: 'snapshot', unconfirmed: [], busy: false })
  })

  it('引擎自处置 toast 复用 shouldShowToast 去重：连续失败同文案 5s 窗口只弹一次', async () => {
    const notes = await setup()
    vi.mocked(shouldShowToast).mockReturnValueOnce(true).mockReturnValueOnce(false)
    saveMock.mockRejectedValue(new Error('offline'))
    notes.edit('n2', 'a')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    notes.edit('n2', 'b')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(2)
    expect(notes.saveStates['n2']).toBe('error')
    expect(shouldShowToast).toHaveBeenCalledWith('notes-save:notes.panel.saveFailed')
    expect(messageError).toHaveBeenCalledTimes(1) // 窗口内第二次被去重
  })

  it('在途失败不阻断 trailing：PUT #1 网络失败后已登记的补发照常发出', async () => {
    const notes = await setup()
    const first = pendSave()
    notes.edit('n2', 'v1')
    const p1 = notes.flushSave('n2')
    notes.edit('n2', 'v2')
    const p2 = notes.flushSave('n2')
    saveMock.mockResolvedValueOnce({ data: { id: 'n2', title: '', content: 'v2', updatedAt: B1, size: 2 } })
    first.reject(new Error('network down'))
    await p1
    await p2
    expect(saveMock).toHaveBeenCalledTimes(2)
    expect(bodies()[1]).toEqual({ content: 'v2', baseUpdatedAt: NOW }) // 失败那发未刷新基准
    expect(notes.saveStates['n2']).toBe('idle')
  })

  it('trashNote 在途保存：迟到响应不复活状态，基准/祖先正文/未确认环同步清理', async () => {
    const notes = await setup()
    const pend = pendSave()
    notes.edit('n2', 'late')
    const debounced = vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await vi.advanceTimersByTimeAsync(1) // PUT 在途
    await notes.trashNote('n2')
    pend.resolve({ data: { id: 'n2', title: '', content: 'late', updatedAt: B1, size: 4 } })
    await debounced
    await flushPromises()
    expect(removeMock).toHaveBeenCalledWith('n2')
    expect(notes.saveStates['n2']).toBeUndefined() // 原实现会被迟到响应回写成 idle
    expect(notes.saveLaneState('n2')).toEqual({ baseUpdatedAt: undefined, baseContent: undefined, unconfirmed: [], busy: false })
  })

  it('用我的覆盖在途期间车道补发撞真冲突：覆盖成功后清条，本地续写回 dirty 重排防抖（不谎报已保存）', async () => {
    const notes = await setup()
    const conflict409 = (currentContent: string, at: string) =>
      ({ status: 409, data: { code: 'notes.conflict', currentContent, currentUpdatedAt: at } })
    const SRV = '2026-11-07T11:00:05.000Z'
    // 挂起句柄按 saveMock 的调用序预先排入（Once 队列 FIFO）：#2 重试 / #3 覆盖 / #4 补发
    saveMock.mockRejectedValueOnce(conflict409('srv', SRV))
    const retry = pendSave()
    const overwritePend = pendSave()
    const late = pendSave()
    notes.edit('n2', 'A0')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(notes.conflict.value).not.toBeNull() // 真冲突挂条
    // 挂起期间续写 → 防抖重试 PUT #2 在途（旧基准）
    notes.edit('n2', 'A')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    // 再续写（定时器未到）即点「用我的覆盖」：令牌递增 + 覆盖 PUT #3 在途（车道外直发，
    // 无基准）——覆盖正文 'AB' 未经过任何已发送的 PUT（不在未确认发送环里）
    notes.edit('n2', 'AB')
    const overwriting = notes.resolveConflictOverwrite()
    expect(notes.conflict.value).toBeNull()
    // 覆盖在途期间继续输入 → 定时器在 PUT #2 在途中到期 → trailing 登记
    notes.edit('n2', 'ABC')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    expect(saveMock).toHaveBeenCalledTimes(3)
    // PUT #2 的 409 迟到：令牌已递增 → 过期；trailing 补发 PUT #4（覆盖响应未到、基准未刷新）
    retry.reject(conflict409('srv', SRV))
    await flushPromises()
    expect(notes.conflict.value).toBeNull()
    expect(saveMock).toHaveBeenCalledTimes(4)
    expect(bodies()[3]).toEqual({ content: 'ABC', baseUpdatedAt: NOW })
    // PUT #4 先于覆盖响应到达：服务端已是覆盖写入的 'AB'——不在环里、≠ 祖先正文 → 真冲突重挂
    late.reject(conflict409('AB', '2026-11-07T12:00:00Z'))
    await flushPromises()
    expect(notes.conflict.value).toEqual({ noteId: 'n2', currentContent: 'AB', currentUpdatedAt: '2026-11-07T12:00:00Z' })
    expect(notes.saveStates['n2']).toBe('error')
    // 覆盖后到：成功落盘 → 清同篇冲突条；本地正文已偏离本发确认的正文 → dirty + 重排
    overwritePend.resolve({ data: { id: 'n2', title: '', content: 'AB', updatedAt: '2026-11-07T12:00:00Z', size: 2 } })
    await overwriting
    await flushPromises()
    expect(notes.conflict.value).toBeNull()
    expect(notes.saveStates['n2']).toBe('dirty') // 原收口落 idle——谎报已保存
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(5)
    expect(bodies()[4]).toEqual({ content: 'ABC', baseUpdatedAt: '2026-11-07T12:00:00Z' }) // 携覆盖刷新后的基准
    expect(notes.saveStates['n2']).toBe('idle')
  })

  it('另存为新篇与挂起重试并发：等待窗内补发的迟到 409 不重挂原篇冲突条（原篇已回落 idle）', async () => {
    const notes = await setup()
    const SRV = '2026-11-07T11:00:05.000Z'
    const srvConflict = { status: 409, data: { code: 'notes.conflict', currentContent: 'srv', currentUpdatedAt: SRV } }
    // 挂起句柄按 saveMock 的调用序预先排入（Once 队列 FIFO）：#1 首发 409 / #2 重试 / #3 补发
    saveMock.mockRejectedValueOnce(srvConflict)
    const retry = pendSave()
    const trailingPut = pendSave()
    notes.edit('n2', 'mine')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(notes.conflict.value).not.toBeNull()
    // 挂起期间续写 → 防抖重试 PUT 在途；再续写 + 失焦 → trailing 登记
    notes.edit('n2', 'mine v2')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    notes.edit('n2', 'mine v3')
    void notes.flushSave('n2')
    // 点「另存为新篇」：createNote 挂起（等待窗）
    let createResolve!: (v: { data: ReturnType<typeof full> }) => void
    createMock.mockImplementationOnce(() => new Promise((res) => { createResolve = res }))
    const saving = notes.resolveConflictSaveAsNew()
    expect(notes.conflict.value).toBeNull()
    // 窗内：重试的 409 迟到 → trailing 补发（旧基准，在途）
    retry.reject(srvConflict)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(3)
    expect(bodies()[2]).toEqual({ content: 'mine v3', baseUpdatedAt: NOW })
    // createNote 返回：原篇回落 + 令牌再递增 + 窗内重挂的冲突条清掉；新篇落盘
    createResolve({ data: full('n-new', '', '') })
    await saving
    await flushPromises()
    expect(notes.contents['n2']).toBe('srv')
    expect(notes.saveStates['n2']).toBe('idle')
    expect(notes.conflict.value).toBeNull()
    expect(saveMock).toHaveBeenLastCalledWith('n-new', expect.objectContaining({ content: 'mine v3' }))
    // 补发的 409 迟到：令牌已递增 → 过期不落地，不重挂
    trailingPut.reject(srvConflict)
    await flushPromises()
    expect(notes.conflict.value).toBeNull()
    expect(notes.saveStates['n2']).toBe('idle')
    expect(saveMock.mock.calls.filter(c => c[0] === 'n2')).toHaveLength(3) // 零额外补发
  })
})

// ══════════ 真冲突自动合并（P-20261205-2）：引擎装配面 ══════════
// 车道第三判分流在 useNotesSaveLane.test.ts；合并纯函数矩阵在 utils/notesMerge.test.ts。
// 本段守引擎闭包的写回/重基/提示/暂缓续存装配与「不可合并仍挂条」的回归锚。

describe('真冲突自动合并（P-20261205-2）', () => {
  const conflict409 = (currentContent: string, at: string) =>
    ({ status: 409, data: { code: 'notes.conflict', currentContent, currentUpdatedAt: at } })

  it('dirty 期间外部纯尾追加：无冲突条、编辑面为合并正文、重试携 currentUpdatedAt、info 提示', async () => {
    const notes = await setup()
    notes.edit('n2', '本地草稿') // dirty（防抖窗内；n2=活动篇已载入，祖先正文在册）
    // 外部（agent 沉淀节）在祖先正文上尾追加：server = base + '\n\n## 节'
    // Once 队列 FIFO：首发 409 → 第三判合并 → 重试收口（桩须在定时器推进前排好）
    saveMock.mockRejectedValueOnce(conflict409('content of n2\n\n## 外部节', B1))
    saveMock.mockImplementationOnce((_noteId, body) =>
      Promise.resolve({ data: { id: _noteId, title: '', content: body.content, updatedAt: B2, size: body.content.length } }))
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(2)
    // k 归一：local 无尾随换行、ins 自带 2 枚前导 → 恰好空行分隔，本地文字不重复
    expect(bodies()[1]).toEqual({ content: '本地草稿\n\n## 外部节', baseUpdatedAt: B1 })
    expect(notes.contents['n2']).toBe('本地草稿\n\n## 外部节')
    expect(notes.conflict.value).toBeNull()
    expect(notes.saveStates['n2']).toBe('idle')
    expect(notes.saveLaneState('n2').baseUpdatedAt).toBe(B2) // 基准已推进（applySaved 收口）
    expect(messageMock.info).toHaveBeenCalledWith('notes.panel.autoMerged')
    expect(messageError).not.toHaveBeenCalled()
  })

  it('外部整体替换（非尾追加）：合并返回 null 仍挂条——notes-global/notes-tags e2e 注入形态的回归锚', async () => {
    const notes = await setup()
    notes.edit('n2', '本地草稿')
    saveMock.mockRejectedValueOnce(conflict409('srv 全新内容', B1))
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(1) // 零重试
    expect(notes.conflict.value).toEqual({ noteId: 'n2', currentContent: 'srv 全新内容', currentUpdatedAt: B1 })
    expect(notes.saveStates['n2']).toBe('error')
    expect(notes.contents['n2']).toBe('本地草稿') // 编辑面不动
    expect(messageMock.info).not.toHaveBeenCalled()
  })

  it('祖先陈旧（未确认发送为 server 前缀）：以环内发送为祖先合并，本地文字不重复', async () => {
    const notes = await setup()
    notes.edit('n2', 'abcd') // 本窗实发 abcd（响应将丢失）；期间 agent 在 abcd 上追加节
    saveMock.mockRejectedValueOnce(conflict409('abcd\n\n## 节', B1)) // 响应丢失后重试撞上外部追加
    saveMock.mockImplementationOnce((_noteId, body) =>
      Promise.resolve({ data: { id: _noteId, title: '', content: body.content, updatedAt: B2, size: body.content.length } }))
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    // 祖先闸取最长前缀 abcd（环内发送，长于 base 的 content of n2）——本地文字不成 abcdd 形重复
    expect(bodies()[1]).toEqual({ content: 'abcd\n\n## 节', baseUpdatedAt: B1 })
    expect(notes.contents['n2']).toBe('abcd\n\n## 节')
    expect(notes.conflict.value).toBeNull()
  })

  it('两轮上限：合并轮之后服务端继续被写（每轮仍可合并）→ 首发外至多 2 轮回落冲突条', async () => {
    const notes = await setup()
    notes.edit('n2', 'local')
    // 轮 1：agent 在 base 上追加 s1 → 合并 contents='local\n\ns1'
    // 轮 2：agent 在本窗已落盘的 'local\n\ns1' 上追加 s2 → 再合并
    // 轮 3：服务端再被写——轮数已到上限，回落冲突条
    saveMock.mockRejectedValueOnce(conflict409('content of n2\n\ns1', B1))
    saveMock.mockRejectedValueOnce(conflict409('local\n\ns1\n\ns2', B2))
    saveMock.mockRejectedValue(conflict409('local\n\ns1\n\ns2\n\ns3', '2026-11-07T11:00:03.000Z'))
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(1 + 2)
    expect(notes.contents['n2']).toBe('local\n\ns1\n\ns2') // 前两轮合并结果保留
    expect(notes.conflict.value).not.toBeNull()
    expect(notes.saveStates['n2']).toBe('error')
  })

  it('合并后成功落盘清挂起冲突条：先真冲突挂条（不可合并），续写重试经合并成功 → 条与 error 态一并化解', async () => {
    const notes = await setup()
    notes.edit('n2', 'mine v1')
    saveMock.mockRejectedValueOnce(conflict409('srv 全新内容', B1)) // 替换 → 挂条
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(notes.conflict.value).not.toBeNull()
    // 挂起期间续写 → 防抖重试：这次外部在「本窗已落盘的正文」上尾追加（agent 接续沉淀）
    notes.edit('n2', 'mine v1 续')
    saveMock.mockRejectedValueOnce(conflict409('mine v1 续\n\n## 后续节', B2))
    saveMock.mockImplementationOnce((_noteId, body) =>
      Promise.resolve({ data: { id: _noteId, title: '', content: body.content, updatedAt: '2026-11-07T11:00:03.000Z', size: body.content.length } }))
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(bodies()[2]).toEqual({ content: 'mine v1 续\n\n## 后续节', baseUpdatedAt: B2 })
    expect(notes.conflict.value).toBeNull() // 成功落盘清条（评审必改④沿袭）
    expect(notes.saveStates['n2']).toBe('idle')
  })

  it('IME 合成期暂缓落面：登记 held 零补发零冲突条，合成结束 applyHeldAutoMerge 续存落盘', async () => {
    const notes = await setup()
    let composing = false
    notes.setAutoMergeBridge({
      capture: () => null,
      isComposing: () => composing,
      onMergedWrite: () => {},
    })
    const first = pendSave() // 首发挂起句柄：409 在合成开启后才投递
    notes.edit('n2', '输入中的草稿')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises() // 首发在途；此刻用户进入 IME 合成
    composing = true
    first.reject(conflict409('content of n2\n\n## 外部节', B1))
    await flushPromises() // 409 → 第三判 → held
    expect(saveMock).toHaveBeenCalledTimes(1) // 零补发
    expect(notes.conflict.value).toBeNull() // 零冲突条
    expect(notes.contents['n2']).toBe('输入中的草稿') // 合成期编辑面不动
    expect(notes.saveStates['n2']).toBe('dirty') // saving 复位：仍有待落盘修改
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS * 3)
    await flushPromises()
    expect(saveMock).toHaveBeenCalledTimes(1) // 门控生效：持有期间 flushSave/edit 零排队
    // 合成结束：续存——写回合并正文并落盘
    composing = false
    saveMock.mockImplementationOnce((_noteId, body) =>
      Promise.resolve({ data: { id: _noteId, title: '', content: body.content, updatedAt: B2, size: body.content.length } }))
    notes.applyHeldAutoMerge()
    await flushPromises()
    expect(notes.contents['n2']).toBe('输入中的草稿\n\n## 外部节')
    expect(bodies()[1]).toEqual({ content: '输入中的草稿\n\n## 外部节', baseUpdatedAt: B1 })
    expect(notes.saveStates['n2']).toBe('idle')
    expect(messageMock.info).toHaveBeenCalledWith('notes.panel.autoMerged')
    notes.setAutoMergeBridge(null)
  })

  it('裁决接管（bumpSaveToken）同步作废未确认发送环：覆盖在途期间环内旧发送不再被合并误认外部追加', async () => {
    const notes = await setup()
    saveMock.mockRejectedValueOnce(conflict409('srv', '2026-11-07T11:00:05.000Z'))
    notes.edit('n2', 'A0')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    expect(notes.conflict.value).not.toBeNull() // 'srv' 不可合并 → 挂条
    const retry = pendSave() // 重试 PUT #2 挂起（发送后环=[A0, A]）
    notes.edit('n2', 'A')
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    // 点「用我的覆盖」（直发挂起在途）：令牌递增 + 环作废——旧发送不再是可判定对象
    const overwritePend = pendSave()
    const overwriting = notes.resolveConflictOverwrite()
    expect([...notes.saveLaneState('n2').unconfirmed]).toEqual([])
    // 覆盖在途期间车道补发 'ABC'（trailing），其 409 先到且 server=覆盖正文 'AB'：
    // 无环前缀可借（旧环已作废，环内只有补发正文 ABC）→ 合并 null → 挂条
    notes.edit('n2', 'ABC')
    const late = pendSave() // 补发 PUT #4 挂起
    await vi.advanceTimersByTimeAsync(NOTES_SAVE_DEBOUNCE_MS)
    await flushPromises()
    retry.reject(conflict409('srv', '2026-11-07T11:00:05.000Z')) // 令牌已递增 → stale
    await flushPromises()
    late.reject(conflict409('AB', '2026-11-07T12:00:00Z'))
    await flushPromises()
    expect(notes.conflict.value).toEqual({ noteId: 'n2', currentContent: 'AB', currentUpdatedAt: '2026-11-07T12:00:00Z' })
    // 收口对照：覆盖后到 → 成功落盘清条（P-20261205-1 行为沿袭）
    overwritePend.resolve({ data: { id: 'n2', title: '', content: 'AB', updatedAt: '2026-11-07T12:00:00Z', size: 2 } })
    await overwriting
    await flushPromises()
    expect(notes.conflict.value).toBeNull()
  })
})
