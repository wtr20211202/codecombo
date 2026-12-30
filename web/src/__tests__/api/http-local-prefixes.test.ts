// LOCAL_PREFIXES 拦截器测试（P-20261213-1 S3）：解除 /browse /clone 本机固定——
// 远程上下文下四条请求（GET /browse、POST /clone、POST /clone/branches、
// POST /clone/:taskId/cancel）改写为 /proxy/<id>/api/…，管理面 /settings
// /instances /ui-state /system/network 仍原样不改写（把固定清单钉死）。
// 本文件局部覆盖 setup.ts 的全局 axios mock（http-retry.test.ts 同款形态）：
// 捕获 http.ts 注册的请求拦截器 handlers，离线驱动改写逻辑，不发真网络请求。
const h = vi.hoisted(() => {
  const captured = {
    requestHandlers: [] as Array<(config: Record<string, unknown>) => Record<string, unknown>>,
  }
  const apiInstance = {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
    interceptors: {
      request: {
        use: (fn: (config: Record<string, unknown>) => Record<string, unknown>) => {
          captured.requestHandlers.push(fn)
        },
      },
      response: { use: vi.fn() },
    },
  }
  return { captured, apiInstance }
})

vi.mock('axios', () => ({ default: { create: vi.fn(() => h.apiInstance) } }))

import { setInstanceContext } from '@/api/http'
import { LOCAL_PREFIXES } from '@/api/http'

// http.ts 依次注册 3 个请求拦截器（中止信号 / 远程代理改写 / 解锁头）；
// 改写逻辑在第二个
const rewrite = h.captured.requestHandlers[1]

function runRewrite(url: string): Record<string, unknown> {
  return rewrite({ url, baseURL: '/api', headers: {} })
}

describe('LOCAL_PREFIXES（P-20261213-1 解除 /browse /clone 本机固定）', () => {
  afterEach(() => {
    setInstanceContext(null, false)
  })

  it('本机上下文：任何路径都不改写', () => {
    setInstanceContext(null, false)
    for (const url of ['/browse', '/clone', '/settings', '/projects/p1']) {
      const cfg = runRewrite(url)
      expect(cfg.url).toBe(url)
      expect(cfg.baseURL).toBe('/api')
    }
  })

  it('远程上下文：解除固定的 /browse /clone 三端点 + cancel 全部落代理路径', () => {
    setInstanceContext('inst-1', true)
    const cases: Array<[string, string]> = [
      ['/browse', '/proxy/inst-1/api/browse'],
      ['/clone', '/proxy/inst-1/api/clone'],
      ['/clone/branches', '/proxy/inst-1/api/clone/branches'],
      ['/clone/task-9/cancel', '/proxy/inst-1/api/clone/task-9/cancel'],
    ]
    for (const [url, expected] of cases) {
      const cfg = runRewrite(url)
      expect(cfg.url, url).toBe(expected)
      // 改写后清 baseURL 走绝对路径（既有契约）
      expect(cfg.baseURL, url).toBe('')
    }
  })

  it('远程上下文：管理面仍固定本机——/settings /instances /ui-state /system/network 不改写', () => {
    setInstanceContext('inst-1', true)
    for (const url of ['/settings', '/instances', '/tokens', '/ui-state', '/system/network']) {
      const cfg = runRewrite(url)
      expect(cfg.url, url).toBe(url)
      expect(cfg.baseURL, url).toBe('/api')
    }
  })

  it('远程上下文：普通实例数据面照常改写（回归锚）', () => {
    setInstanceContext('inst-1', true)
    const cfg = runRewrite('/projects/p1/notes')
    expect(cfg.url).toBe('/proxy/inst-1/api/projects/p1/notes')
  })

  it('固定清单本身不含 /browse /clone（把解开钉死，防回潮）', () => {
    expect(LOCAL_PREFIXES).not.toContain('/browse')
    expect(LOCAL_PREFIXES).not.toContain('/clone')
    expect(LOCAL_PREFIXES).toContain('/settings')
  })
})
