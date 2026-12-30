import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

// 超时与断连分文案（P-20261223-5 S4）：ECONNABORTED/ETIMEDOUT 是客户端超时
//（服务多半活着只是慢）——弹「请求超过 N 秒未返回，服务可能正忙」（秒数取
// error.config.timeout，为 0/缺省时用无秒数措辞）；真断连（Network Error）
// 维持 errors.network。前提已核（axios ^1.17）：主动取消是 ERR_CANCELED 且在
// 上方单独处理，实例切换的全量取消不会误入本分支。
// 本文件沿用 http-diag.test.ts 的拦截器捕获模式，离线驱动。
const h = vi.hoisted(() => {
  const captured = {
    responseErrorHandlers: [] as Array<(error: unknown) => Promise<unknown>>,
  }
  const apiInstance = {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
    interceptors: {
      request: { use: () => { /* 本组用例不关心请求拦截器 */ } },
      response: {
        use: (_onOk: unknown, onError: (error: unknown) => Promise<unknown>) => {
          captured.responseErrorHandlers.push(onError)
        },
      },
    },
  }
  return { captured, apiInstance }
})

vi.mock('axios', () => ({ default: { create: vi.fn(() => h.apiInstance) } }))

import { setInstanceContext } from '@/api/http' // 真实值导入：驱动 http.ts 装配拦截器（type-only import 不会加载模块）
import { useErrorLogStore } from '@/stores/errorLog'
import type { AppError } from '@/api/error-types'

// http.ts 只注册 1 个响应拦截器（错误分类入账）
const onResponseError = h.captured.responseErrorHandlers[0]

// 驱动响应拦截器错误分支并接住拒绝值（拦截器契约是 reject(AppError)）
function rejectOf(error: Record<string, unknown>): Promise<AppError> {
  return onResponseError(error).then(
    () => { throw new Error('expected rejection') },
    (e: AppError) => e,
  )
}

describe('超时与断连分文案（P-20261223-5 S4）', () => {
  beforeEach(() => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })
  afterEach(() => vi.restoreAllMocks())

  it('ECONNABORTED 带 timeout 上限：报「请求超过 N 秒未返回，服务可能正忙」', async () => {
    const e = await rejectOf({
      message: 'timeout of 30000ms exceeded',
      code: 'ECONNABORTED',
      config: { method: 'get', url: '/api/instances/check-batch', timeout: 30000 },
      response: undefined,
    })
    expect(e.userMessage).toBe('请求超过 30 秒未返回，服务可能正忙')
    expect(e.rawMessage).toBe('请求超过 30 秒未返回，服务可能正忙')
    // 诊断分类不动（timedOut 独立标注，错误中心可见）
    const entry = useErrorLogStore().logs.at(-1)
    expect(entry?.timedOut).toBe(true)
    expect(entry?.errorClass).toBe('timeout')
  })

  it('ECONNABORTED timeout 为 0（浏览器诊断口径）：用无秒数措辞', async () => {
    const e = await rejectOf({
      message: 'timeout of 0ms exceeded',
      code: 'ECONNABORTED',
      config: { method: 'get', url: '/api/x', timeout: 0 },
      response: undefined,
    })
    expect(e.userMessage).toBe('请求长时间未返回，服务可能正忙')
  })

  it('ECONNABORTED 无 timeout 缺省：用无秒数措辞', async () => {
    const e = await rejectOf({
      message: 'timeout of 1000ms exceeded',
      code: 'ECONNABORTED',
      config: { method: 'get', url: '/api/x' },
      response: undefined,
    })
    expect(e.userMessage).toBe('请求长时间未返回，服务可能正忙')
  })

  it('ETIMEDOUT（连接层超时）同走超时文案：1 秒上限报「请求超过 1 秒未返回」', async () => {
    const e = await rejectOf({
      message: 'timeout of 1000ms exceeded',
      code: 'ETIMEDOUT',
      config: { method: 'get', url: '/api/x', timeout: 1000 },
      response: undefined,
    })
    expect(e.userMessage).toBe('请求超过 1 秒未返回，服务可能正忙')
  })

  it('真断连（Network Error）：维持 errors.network 原文', async () => {
    const e = await rejectOf({
      message: 'Network Error',
      config: { method: 'get', url: '/api/x' },
      response: undefined,
    })
    expect(e.userMessage).toBe('网络连接异常，请检查服务是否启动')
    expect(e.rawMessage).toBe('网络连接异常，请检查服务是否启动')
  })

  it('ERR_CANCELED（实例切换全量取消）：提前返回不进超时文案', async () => {
    const e = await rejectOf({
      message: 'canceled',
      code: 'ERR_CANCELED',
      config: { method: 'get', url: '/api/x', timeout: 30000 },
      response: undefined,
    })
    expect(e.rawMessage).toBe('request canceled')
    expect(e.userMessage).toBeUndefined()
    // 取消不入错误中心（early return，http-diag 同款口径）
    const before = useErrorLogStore().logs.length
    await rejectOf({
      message: 'canceled',
      code: 'ERR_CANCELED',
      config: { method: 'get', url: '/api/x', timeout: 30000 },
      response: undefined,
    }).catch(() => undefined)
    expect(useErrorLogStore().logs.length).toBe(before)
  })
})
