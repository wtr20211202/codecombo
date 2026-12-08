import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

// 调用方自处置的预期状态码（P-20261205-1 silentStatuses）：本文件局部覆盖 setup.ts 的
// 全局 axios mock（http-retry/http-diag 同款拦截器捕获模式）——真实捕获 http.ts 注册
// 的响应拦截器错误分支，离线驱动「命中状态码 → 不弹 toast 不写 console、错误中心
// 照常入账不标 silent」整链，不发真网络请求。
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
  // 全局 toast 记录器（App.vue 注入位 setMessageApi）
  const message = { error: vi.fn(), warning: vi.fn(), success: vi.fn(), info: vi.fn(), loading: vi.fn() }
  return { captured, apiInstance, message }
})

vi.mock('axios', () => ({ default: { create: vi.fn(() => h.apiInstance) } }))
// toast 去重窗口是模块级全局态且无复位口——本组要逐例断言「弹/不弹」，桩成恒放行
vi.mock('@/utils/toastDedupe', () => ({ shouldShowToast: vi.fn(() => true) }))

import { setMessageApi, setInstanceContext } from '@/api/http'
import { AppError } from '@/api/error-types'
import { useErrorLogStore } from '@/stores/errorLog'
import { buildBrowserDiagnosticsPayload, clearBrowserDiagnostics } from '@/utils/browserDiagnostics'

// http.ts 只注册 1 个响应拦截器（错误分类入账）
const onResponseError = h.captured.responseErrorHandlers[0]

interface DriveOpts {
  status: number
  code?: string
  config?: Record<string, unknown>
  url?: string
}

/** 驱动响应拦截器错误分支；返回 reject 的 AppError（拦截器契约） */
async function drive(opts: DriveOpts): Promise<AppError> {
  const err = {
    message: 'Request failed',
    config: { method: 'put', url: opts.url ?? '/notes/n1', ...opts.config },
    response: {
      status: opts.status,
      headers: {},
      data: { error: 'note was modified externally', code: opts.code, currentContent: 'srv' },
    },
  }
  return onResponseError(err).then(
    () => { throw new Error('expected rejection') },
    (e: AppError) => e,
  )
}

describe('axios silentStatuses——调用方自处置的预期状态码（P-20261205-1）', () => {
  let consoleSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    consoleSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    h.message.error.mockClear()
    setMessageApi(h.message as never)
    setInstanceContext(null, false)
    useErrorLogStore().clear()
    clearBrowserDiagnostics()
  })
  afterEach(() => {
    consoleSpy.mockRestore()
    setMessageApi(null as never)
  })

  it('命中：409 notes.conflict + silentStatuses:[409] → 不弹全局 toast、不写 console.error', async () => {
    const appErr = await drive({ status: 409, code: 'notes.conflict', config: { silentStatuses: [409] } })
    expect(h.message.error).not.toHaveBeenCalled()
    expect(consoleSpy).not.toHaveBeenCalled()
    // 调用方仍拿到结构化载荷（引擎据此分类自愈/挂冲突条）
    expect(appErr).toBeInstanceOf(AppError)
    expect(appErr.status).toBe(409)
    expect(appErr.data).toMatchObject({ code: 'notes.conflict', currentContent: 'srv' })
  })

  it('命中仍照常入账且不标 silent（诊断导出口径不受影响——与整请求 silent 的区别）', async () => {
    await drive({ status: 409, code: 'notes.conflict', config: { silentStatuses: [409] } })
    const entry = useErrorLogStore().logs[0]
    expect(entry).toMatchObject({ method: 'PUT', url: '/notes/n1', status: 409, code: 'notes.conflict' })
    expect(entry.silent).toBeUndefined() // 不标 silent
    expect(entry.userMessage).toContain('笔记已被外部修改')
    // 诊断导出：非 silent 的 4xx 条目保留（silent 4xx 才被默认滤除）
    const diag = buildBrowserDiagnosticsPayload().entries.find(e => e.status === 409)
    expect(diag).toBeTruthy()
    expect(diag?.silent).not.toBe(true)
  })

  it('未声明 silentStatuses 的 409：全局 toast + console.error 零变化', async () => {
    await drive({ status: 409, code: 'notes.conflict', config: {} })
    expect(h.message.error).toHaveBeenCalledTimes(1)
    expect(consoleSpy).toHaveBeenCalledTimes(1)
    expect(useErrorLogStore().logs[0]?.silent).toBeUndefined()
  })

  it('声明了但状态未命中：仅对列出的状态码抑制——500 照常 toast + console.error', async () => {
    await drive({ status: 500, code: undefined, config: { silentStatuses: [409] } })
    expect(h.message.error).toHaveBeenCalledTimes(1)
    expect(consoleSpy).toHaveBeenCalledTimes(1)
    expect(useErrorLogStore().logs[0]).toMatchObject({ status: 500 })
  })

  it('整请求 silent 对照：条目标 silent（既有语义不变）——silentStatuses 不改这条口径', async () => {
    await drive({ status: 409, code: 'notes.conflict', config: { silent: true } })
    expect(h.message.error).not.toHaveBeenCalled()
    expect(consoleSpy).not.toHaveBeenCalled()
    expect(useErrorLogStore().logs[0]?.silent).toBe(true)
  })

  it('非数组/空数组声明不抑制（防御：配置形态坏不吞故障提示）', async () => {
    await drive({ status: 409, code: 'notes.conflict', config: { silentStatuses: '409' } })
    expect(h.message.error).toHaveBeenCalledTimes(1)
    useErrorLogStore().clear()
    h.message.error.mockClear()
    await drive({ status: 409, code: 'notes.conflict', config: { silentStatuses: [] } })
    expect(h.message.error).toHaveBeenCalledTimes(1)
  })
})
