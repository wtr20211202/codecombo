import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

// 批量探测限时返回的前端收口（P-20261223-5 S4）：服务端最多等 3s 应答，带
// pending 的结果表示本轮还有实例没探完——store 5s 后复查、至多 3 次；复查与
// 并发触发沿用 _probeReq 在途去重。旧服务端无 pending 字段，链路自然不启用。

const api = vi.hoisted(() => ({
  list: vi.fn(),
  checkBatch: vi.fn(),
  check: vi.fn(),
  add: vi.fn(),
  remove: vi.fn(),
  update: vi.fn(),
}))
vi.mock('../api/client', () => ({
  instanceApi: api,
  setInstanceContext: vi.fn(),
  cancelAllRequests: vi.fn(),
}))

vi.mock('../router', () => ({
  default: { currentRoute: { value: { name: '' } }, push: vi.fn() },
}))
vi.mock('./project', () => ({ useProjectStore: () => ({ currentProject: null, currentProjectId: '', projects: [], fetchProjects: vi.fn() }) }))
vi.mock('./changes', () => ({ useChangesStore: () => ({ files: [] }) }))
vi.mock('./console', () => ({ useConsoleStore: () => ({ clear: vi.fn() }) }))
vi.mock('./errorLog', () => ({ useErrorLogStore: () => ({ clear: vi.fn() }) }))
vi.mock('./notification', () => ({ useNotificationStore: () => ({ switchInstance: vi.fn(), addLocal: vi.fn(), add: vi.fn() }) }))
vi.mock('../utils/projectMatch', () => ({ matchEquivalentProject: () => null }))
vi.mock('../i18n', () => ({ default: { global: { t: (k: string) => k } } }))

import { useInstanceStore, type Instance } from './instance'

const remote = {
  id: 'r1', name: 'peer', url: 'https://peer.example.com', isLocal: false,
  status: 'unknown', createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z',
}

/** 每跳批量结果（pending 收尾复查的驱动源） */
let batchQueue: Array<{ id: string; status: string; version?: string; pending?: boolean }>[] = []

async function flush() {
  await vi.advanceTimersByTimeAsync(0)
}

beforeEach(() => {
  vi.useFakeTimers()
  setActivePinia(createPinia())
  batchQueue = []
  api.list.mockReset().mockResolvedValue({ data: [remote] })
  api.check.mockReset()
  api.checkBatch.mockReset()
  api.checkBatch.mockImplementation(async () => {
    const next = batchQueue.shift()
    return { data: next ?? [{ id: 'r1', status: 'online', version: '0.0.9' }] }
  })
})

afterEach(() => {
  vi.useRealTimers()
})

function seedStore(): Instance {
  const store = useInstanceStore()
  // fetchInstances 会触发首查；直接铺列表 + 手动探测更可控。
  // 返回单实例本体（本组用例恒单远程实例）：调用点直读字段，
  // 不做数组索引（noUncheckedIndexedAccess 下逐点非空断言散落难读）
  const inst = { ...remote, status: 'unknown' } as Instance
  store.instances = [inst]
  return inst
}

describe('批量探测 pending 收尾复查（P-20261223-5 S4）', () => {
  it('首查带 pending：5s 后复查，收尾即取新状态并停表', async () => {
    const inst = seedStore()
    batchQueue.push([{ id: 'r1', status: 'unknown', pending: true }])
    batchQueue.push([{ id: 'r1', status: 'online', version: '0.0.9' }])

    const store = useInstanceStore()
    void store.checkAllInstances(true)
    await flush()
    expect(api.checkBatch).toHaveBeenCalledTimes(1)
    expect(inst.status).toBe('unknown') // 上次已知，未臆造 offline

    await vi.advanceTimersByTimeAsync(5000)
    expect(api.checkBatch).toHaveBeenCalledTimes(2)
    expect(inst.status).toBe('online')
    expect(inst.version).toBe('0.0.9')

    // 收尾后不再有后续复查
    await vi.advanceTimersByTimeAsync(30000)
    expect(api.checkBatch).toHaveBeenCalledTimes(2)
  })

  it('持续 pending：至多复查 3 次（1 + 3 = 4 次探测）后接受上次已知', async () => {
    const inst = seedStore()
    for (let i = 0; i < 4; i++) {
      batchQueue.push([{ id: 'r1', status: 'offline', pending: true }])
    }
    const store = useInstanceStore()
    void store.checkAllInstances(true)
    await flush()
    await vi.advanceTimersByTimeAsync(5000)
    expect(api.checkBatch).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(5000)
    expect(api.checkBatch).toHaveBeenCalledTimes(3)
    await vi.advanceTimersByTimeAsync(5000)
    expect(api.checkBatch).toHaveBeenCalledTimes(4)
    expect(inst.status).toBe('offline')
    // 第 4 次仍 pending：不再排程
    await vi.advanceTimersByTimeAsync(60000)
    expect(api.checkBatch).toHaveBeenCalledTimes(4)
  })

  it('无 pending（旧服务端或整轮已完成）：不排程复查', async () => {
    seedStore()
    const store = useInstanceStore()
    void store.checkAllInstances(true)
    await flush()
    expect(api.checkBatch).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(60000)
    expect(api.checkBatch).toHaveBeenCalledTimes(1)
  })

  it('复查沿用 _probeReq 在途去重：复查触发时在途探测不叠加', async () => {
    const inst = seedStore()
    // 首查挂起（ promise 未决）——5s 后的复查落在在途窗内，去重共享
    let releaseFirst!: (v: unknown) => void
    api.checkBatch.mockImplementationOnce(() => new Promise((resolve) => { releaseFirst = resolve }))
    const store = useInstanceStore()
    void store.checkAllInstances(true)
    await flush()
    await vi.advanceTimersByTimeAsync(5000)
    expect(api.checkBatch).toHaveBeenCalledTimes(1) // 复查并入在途，未叠加
    releaseFirst({ data: [{ id: 'r1', status: 'online' }] })
    await flush()
    expect(inst.status).toBe('online')
  })
})
