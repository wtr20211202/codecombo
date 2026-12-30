import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'

// getCurrentInstanceContext 可变桩：真实实现是 api/http 的模块级变量（非响应式），
// 用例按需注入本机/远程上下文等价形态
const getCurrentInstanceContextMock = vi.hoisted(() =>
  vi.fn(() => ({ instanceId: null as string | null, isRemote: false })),
)

vi.mock('@/api/http', async () => {
  const actual = await vi.importActual<typeof import('@/api/http')>('@/api/http')
  return { ...actual, getCurrentInstanceContext: getCurrentInstanceContextMock }
})

// 实例 store 最小桩：真 store 拉入 router/全部视图链，单测不需要——但必须是真
// pinia setup store（reactive 解包 ref），否则 watch getter 拿到裸 ref 对象、
// 内值变化不可追踪（回调永不触发）
vi.mock('@/stores/instance', async () => {
  const { defineStore } = await import('pinia')
  const { ref } = await import('vue')
  const useInstanceStore = defineStore('instance', () => {
    const currentInstanceId = ref('local')
    return { currentInstanceId }
  })
  return { useInstanceStore }
})

// Mock WebSocket：构造时记录 url/protocols，回调由测试代码触发
// （useCloneWebSocket.test.ts 同款形态，补静态常量——connect 的 readyState 守卫
//  在替换后的全局 WebSocket 上解析，缺常量会让守卫退化）
class MockWebSocket {
  static instances: MockWebSocket[] = []
  static CONNECTING = 0
  static OPEN = 1
  static CLOSING = 2
  static CLOSED = 3
  url: string
  protocols: string | string[] | undefined
  readyState = MockWebSocket.CONNECTING
  onopen: (() => void) | null = null
  onclose: ((ev: CloseEvent) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onerror: (() => void) | null = null
  close = vi.fn(() => {
    this.readyState = MockWebSocket.CLOSED
  })

  constructor(url: string, protocols?: string | string[]) {
    this.url = url
    this.protocols = protocols
    MockWebSocket.instances.push(this)
  }
}

describe('useOpsChannel（智能操作通道随当前实例重连 P-20261218-3）', () => {
  // 模块级单例（started/ws/timers）+ wsLifecycle 环 + lock 内存令牌都随注册表
  // 重置——每个用例拿到全新模块态（vi.resetModules 后动态 import 保证同 registry）
  let ops: typeof import('@/composables/useOpsChannel')
  let lifecycle: typeof import('@/utils/wsLifecycle')
  let lockMod: typeof import('@/stores/lock')
  let instanceMod: typeof import('@/stores/instance')
  let lockStore: { isLocked: boolean }
  let instanceStore: { currentInstanceId: string }

  beforeEach(async () => {
    vi.resetModules()
    vi.clearAllMocks()
    setActivePinia(createPinia())
    MockWebSocket.instances = []
    getCurrentInstanceContextMock.mockReturnValue({ instanceId: null, isRemote: false })
    lockMod = await import('@/stores/lock')
    lifecycle = await import('@/utils/wsLifecycle')
    instanceMod = await import('@/stores/instance')
    ops = await import('@/composables/useOpsChannel')
    lifecycle.clearWsLifecycle()
    lockMod.setUnlockToken(null)
    lockStore = lockMod.useLockStore()
    lockStore.isLocked = false
    instanceStore = instanceMod.useInstanceStore()
    // @ts-expect-error: 替换全局 WebSocket 供测试
    globalThis.WebSocket = MockWebSocket
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  function lastWs(): MockWebSocket {
    return MockWebSocket.instances[MockWebSocket.instances.length - 1]!
  }

  function openWs(inst: MockWebSocket): void {
    inst.readyState = MockWebSocket.OPEN
    inst.onopen?.()
  }

  /** 模拟 selectInstance 的顺序契约：上下文先就位，再置 currentInstanceId 触发 watch */
  async function switchInstance(instanceId: string): Promise<void> {
    getCurrentInstanceContextMock.mockReturnValue({ instanceId, isRemote: true })
    instanceStore.currentInstanceId = instanceId
    await nextTick()
  }

  describe('getOpsWsUrl', () => {
    it('本机形态：/ws/ops-channel + browserId query（本机 URL 逐字不回归）', () => {
      const url = ops.getOpsWsUrl()
      expect(url).toMatch(/^ws:\/\//)
      expect(url).toContain('/ws/ops-channel?browserId=')
      expect(url).not.toContain('/proxy/')
    })

    it('远程形态：/ws/proxy/<id>/ops-channel + browserId query（设备定向键随握手透传）', () => {
      getCurrentInstanceContextMock.mockReturnValue({ instanceId: 'inst-9', isRemote: true })
      expect(ops.getOpsWsUrl()).toContain('/ws/proxy/inst-9/ops-channel?browserId=')
    })

    it('远程但 instanceId 为空：回落本机 URL（isRemote && instanceId 双守卫）', () => {
      getCurrentInstanceContextMock.mockReturnValue({ instanceId: null, isRemote: true })
      const url = ops.getOpsWsUrl()
      expect(url).toContain('/ws/ops-channel?browserId=')
      expect(url).not.toContain('/proxy/')
    })
  })

  it('init 启动即连本机 URL，重复 init 幂等（App 级单例）', () => {
    ops.initOpsChannel()
    ops.initOpsChannel()
    expect(MockWebSocket.instances).toHaveLength(1)
    expect(MockWebSocket.instances[0]!.url).toContain('/ws/ops-channel?browserId=')
    expect(ops.useOpsChannelState().connected.value).toBe(false)
    openWs(MockWebSocket.instances[0]!)
    expect(ops.useOpsChannelState().connected.value).toBe(true)
  })

  it('实例切换：旧连接有意关闭（生命周期记 intentional、不触发退避重连）并按新实例代理 URL 重连', async () => {
    vi.useFakeTimers()
    ops.initOpsChannel()
    openWs(MockWebSocket.instances[0]!)

    await switchInstance('inst-9')

    // 有意断开：close 调用 + onclose 摘除（主动关闭只记一条，不进退避分支）
    const first = MockWebSocket.instances[0]!
    expect(first.close).toHaveBeenCalledTimes(1)
    expect(first.onclose).toBeNull()
    expect(lifecycle.getWsLifecycleEntries()[0]).toMatchObject({
      path: '/ws/ops-channel',
      intentional: true,
      closeKind: 'normal',
    })
    // 以新 URL 重连：事件源切到当前操作的远程实例
    expect(MockWebSocket.instances).toHaveLength(2)
    expect(lastWs().url).toContain('/ws/proxy/inst-9/ops-channel?browserId=')
    expect(lastWs().url).not.toBe(first.url)
    // 不触发退避重连：推进远超退避封顶（30s）无第三次连接
    await vi.advanceTimersByTimeAsync(65000)
    expect(MockWebSocket.instances).toHaveLength(2)
  })

  it('远程连接异常关闭（1006，子实例侧拒绝经代理的到达形态）：退避重连而非切锁定屏', async () => {
    vi.useFakeTimers()
    ops.initOpsChannel()
    openWs(MockWebSocket.instances[0]!)
    await switchInstance('inst-9')
    expect(MockWebSocket.instances).toHaveLength(2)

    // 子实例侧锁定拒绝不会以 4001 到达（代理先升级前端再拨远端、relayWS 不转发
    // 关闭帧）：前端见 1006，走既有退避重连，锁定屏不被触发
    const second = MockWebSocket.instances[1]!
    second.onclose!({ code: 1006, reason: '', wasClean: false } as CloseEvent)
    await vi.advanceTimersByTimeAsync(0)
    expect(lockStore.isLocked).toBe(false)

    // 退避 5s 起步（attempts=1：5000 × 2^0），到点按同一代理 URL 重连
    await vi.advanceTimersByTimeAsync(5000)
    expect(MockWebSocket.instances).toHaveLength(3)
    expect(lastWs().url).toContain('/ws/proxy/inst-9/ops-channel?browserId=')
    expect(lockStore.isLocked).toBe(false)
  })

  it('中心侧锁定拒绝（真 4001 关闭帧）：applyLockRejection 切锁定屏且不重连', async () => {
    vi.useFakeTimers()
    ops.initOpsChannel()
    MockWebSocket.instances[0]!.onclose!({ code: 4001, reason: '', wasClean: false } as CloseEvent)
    await vi.advanceTimersByTimeAsync(65000)
    expect(lockStore.isLocked).toBe(true)
    expect(lockMod.getUnlockToken()).toBeNull()
    expect(MockWebSocket.instances).toHaveLength(1)
  })

  it('锁定态下切换实例不发起连接，解锁后按新实例 URL 补连', async () => {
    ops.initOpsChannel()
    openWs(MockWebSocket.instances[0]!)

    // 锁定：既有 lock watch 有意断开
    lockStore.isLocked = true
    await nextTick()
    expect(MockWebSocket.instances[0]!.close).toHaveBeenCalledTimes(1)
    expect(MockWebSocket.instances).toHaveLength(1)

    // 锁定态切换：connect() 锁定门控早退，零新连接空转
    await switchInstance('inst-9')
    expect(MockWebSocket.instances).toHaveLength(1)

    // 解锁：lock watch 立即补连——此时读到的是切换后的远程上下文
    lockStore.isLocked = false
    await nextTick()
    expect(MockWebSocket.instances).toHaveLength(2)
    expect(lastWs().url).toContain('/ws/proxy/inst-9/ops-channel?browserId=')
  })
})
