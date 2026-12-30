import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

// 远程实例上下文本地保存提示（P-20261218-1）：http-silent-statuses 同款拦截器捕获
// 模式，但本组同时捕获成功回调 onOk——真实驱动「写方法 + /settings 前缀 + 远程
// 上下文 + 非静默」四道门、5s 去重窗口与 try/catch 红线（提示链路抛错不得把成功
// 响应变成 rejection），不发真网络请求。
// 去重态设计：toastDedupe 是模块级全局且无复位口（见 http-silent-statuses.test.ts
// 注记）——本组刻意【不】mock 它（去重正是要断言的行为），用真实模块 + 假时钟，
// 用例间把系统时间前拨 60s（>5s 窗口）逐例复位。
const h = vi.hoisted(() => {
  const captured = {
    responseOkHandlers: [] as Array<(response: unknown) => unknown>,
    responseErrorHandlers: [] as Array<(error: unknown) => Promise<unknown>>,
  }
  const apiInstance = {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
    interceptors: {
      request: { use: () => { /* 本组不关心请求拦截器 */ } },
      response: {
        use: (onOk: (response: unknown) => unknown, onError: (error: unknown) => Promise<unknown>) => {
          captured.responseOkHandlers.push(onOk)
          captured.responseErrorHandlers.push(onError)
        },
      },
    },
  }
  // 全局 toast 记录器（App.vue 注入位 setMessageApi）
  const message = { error: vi.fn(), warning: vi.fn(), success: vi.fn(), info: vi.fn(), loading: vi.fn() }
  // 惰性 import() 的 store 取用可控桩：远程实例显示名走 getInstanceDisplayName
  // 的非本机分支（返回 name）
  const instanceStore = {
    currentInstance: {
      id: 'inst-remote', name: 'build-farm', url: '', isLocal: false,
      status: 'online' as const, createdAt: '', updatedAt: '',
    },
  }
  return { captured, apiInstance, message, instanceStore }
})

vi.mock('axios', () => ({ default: { create: vi.fn(() => h.apiInstance) } }))
// store 桩：http.ts 提示块内惰性 import('@/stores/instance')——静态导入会与
// stores/instance → api/client → http 成环（生产代码因此才走惰性 import）
vi.mock('@/stores/instance', () => ({ useInstanceStore: () => h.instanceStore }))

import { setMessageApi, setInstanceContext } from '@/api/http'
import i18n from '@/i18n'

// http.ts 只注册 1 个响应拦截器（成功分支 + 错误分支）
const onResponseOk = h.captured.responseOkHandlers[0]

interface OkOpts {
  method?: string
  url?: string
  silent?: boolean
}

/** 驱动响应拦截器成功分支；返回兑现值（应为 response.data，拦截器契约） */
function driveOk(opts: OkOpts = {}): unknown {
  const response = {
    data: { ok: true },
    status: 200,
    headers: {},
    config: {
      method: opts.method ?? 'put',
      url: opts.url ?? '/settings',
      ...(opts.silent !== undefined ? { silent: opts.silent } : {}),
    },
  }
  return onResponseOk(response)
}

// 排空微任务：提示末梢是动态 import().then（微任务即达）。假时钟下 nextTick/
// queueMicrotask 不被桩（vitest 默认 toFake 不含二者），advanceTimersByTimeAsync
// 逐轮让位即可等 mock 模块解析完成、提示落地
async function settleHint(): Promise<void> {
  for (let i = 0; i < 10; i++) await vi.advanceTimersByTimeAsync(0)
}

describe('远程实例上下文保存主设置包的本机提示（P-20261218-1）', () => {
  let clockBase = 0

  beforeEach(() => {
    vi.useFakeTimers()
    // 用例间前拨 60s（>5s 去重窗口）：toastDedupe 模块级无复位口，靠时间前移复位
    clockBase += 60_000
    vi.setSystemTime(clockBase)
    h.message.info.mockClear()
    h.message.error.mockClear()
    h.instanceStore.currentInstance = {
      id: 'inst-remote', name: 'build-farm', url: '', isLocal: false,
      status: 'online' as const, createdAt: '', updatedAt: '',
    }
    setInstanceContext(null, false)
    setMessageApi(h.message as never)
  })
  afterEach(() => {
    setMessageApi(null as never)
    setInstanceContext(null, false)
    vi.useRealTimers()
  })

  it('远程上下文 PUT /settings 成功 → 提示一次，文案带实例显示名', async () => {
    setInstanceContext('inst-remote', true)
    const result = driveOk()
    await settleHint()
    expect(result).toEqual({ ok: true })
    expect(h.message.info).toHaveBeenCalledTimes(1)
    expect(h.message.info).toHaveBeenCalledWith(
      '已保存到本机实例（不随实例切换）——当前远程实例「build-farm」不受影响；需要同步请用设置里的迁移',
    )
  })

  it('同 5s 窗口内第二次保存 → 被去重只提示一次', async () => {
    setInstanceContext('inst-remote', true)
    driveOk()
    await settleHint()
    expect(h.message.info).toHaveBeenCalledTimes(1)
    driveOk()
    await settleHint()
    expect(h.message.info).toHaveBeenCalledTimes(1)
  })

  it('本机上下文 → 不提示', async () => {
    setInstanceContext('local', false)
    driveOk()
    await settleHint()
    expect(h.message.info).not.toHaveBeenCalled()
  })

  it('silent:true（后台同步/偏好回写等）→ 不提示', async () => {
    setInstanceContext('inst-remote', true)
    driveOk({ silent: true })
    await settleHint()
    expect(h.message.info).not.toHaveBeenCalled()
  })

  it('GET /settings → 不提示（只提示写方法）', async () => {
    setInstanceContext('inst-remote', true)
    driveOk({ method: 'get' })
    await settleHint()
    expect(h.message.info).not.toHaveBeenCalled()
  })

  it('非本机固定路径（PUT /notifications/…）→ 不提示', async () => {
    setInstanceContext('inst-remote', true)
    driveOk({ url: '/notifications/n1/read' })
    await settleHint()
    expect(h.message.info).not.toHaveBeenCalled()
  })

  it('POST /tokens → 不提示（令牌增删不在提示面）', async () => {
    setInstanceContext('inst-remote', true)
    driveOk({ method: 'post', url: '/tokens' })
    await settleHint()
    expect(h.message.info).not.toHaveBeenCalled()
  })

  it('DELETE /tokens/:id → 不提示', async () => {
    setInstanceContext('inst-remote', true)
    driveOk({ method: 'delete', url: '/tokens/t-1' })
    await settleHint()
    expect(h.message.info).not.toHaveBeenCalled()
  })

  it('提示链路抛错（i18n.t 抛异常）→ 请求仍以 response.data 正常兑现', async () => {
    setInstanceContext('inst-remote', true)
    const tSpy = vi.spyOn(i18n.global, 't').mockImplementation(() => {
      throw new Error('t boom')
    })
    let result: unknown
    let rejected: unknown
    try {
      result = driveOk()
      await settleHint()
    } catch (e) {
      rejected = e
    }
    tSpy.mockRestore()
    expect(rejected).toBeUndefined()
    expect(result).toEqual({ ok: true })
    expect(h.message.info).not.toHaveBeenCalled()
  })

  it('_message 未注入（如测试环境）→ 静默跳过不抛', async () => {
    setMessageApi(null as never)
    setInstanceContext('inst-remote', true)
    let result: unknown
    let rejected: unknown
    try {
      result = driveOk()
      await settleHint()
    } catch (e) {
      rejected = e
    }
    expect(rejected).toBeUndefined()
    expect(result).toEqual({ ok: true })
  })

  it('实例显示名取不到（name 空）→ 退回 instanceId', async () => {
    h.instanceStore.currentInstance = {
      id: 'inst-remote', name: '', url: '', isLocal: false,
      status: 'online' as const, createdAt: '', updatedAt: '',
    }
    setInstanceContext('inst-remote', true)
    driveOk()
    await settleHint()
    expect(h.message.info).toHaveBeenCalledWith(
      '已保存到本机实例（不随实例切换）——当前远程实例「inst-remote」不受影响；需要同步请用设置里的迁移',
    )
  })
})
