import { describe, expect, it, vi, beforeEach } from 'vitest'
import type { AxiosAdapter } from 'axios'

// 上下文 URL 断言（P-20261212-1）：系统监控面板两路数据源都随当前实例——
//   公开探针走 http.ts 导出的 apiUrl()（本机拼 /api/health、远程拼
//   /proxy/<id>/api/health）；
//   鉴权路（systemHealthApi → /system/health）由既有 axios 请求拦截器改写。
// 本文件驱动「真实 axios 分发链」（http-dedupe.test.ts 同款：importActual +
// 计数 adapter 作网络层），在 adapter 层读改写后的最终 URL，断言远程上下文
// 下两路分别为 /proxy/<id>/api/health 与 /proxy/<id>/api/system/health、
// 本机上下文维持原路径。
const h = vi.hoisted(() => ({
  networkCalls: [] as Array<{ method?: string; url?: string }>,
}))

vi.mock('axios', async (importOriginal) => {
  const real = await importOriginal<typeof import('axios')>()
  const counting: AxiosAdapter = async (config) => {
    h.networkCalls.push({ method: config.method, url: config.url })
    return {
      data: JSON.stringify({ url: config.url }),
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  return {
    default: {
      ...real.default,
      create: (cfg?: Record<string, unknown>) => real.default.create({ ...cfg, adapter: counting }),
    },
  }
})

import { apiUrl, setInstanceContext } from '@/api/http'
import { systemHealthApi } from '@/api/domains/system'

describe('面板两路 URL 随当前实例（P-20261212-1）', () => {
  beforeEach(() => {
    h.networkCalls.length = 0
    setInstanceContext(null, false)
  })

  it('本机上下文：探针 /api/health，鉴权路维持 /system/health + baseURL /api', async () => {
    expect(apiUrl('/health')).toBe('/api/health')
    await systemHealthApi.get({ silent: true })
    expect(h.networkCalls).toHaveLength(1)
    // 本机不改写：adapter 层见相对路径（baseURL 仍由 axios 拼装），即「原路径」
    expect(h.networkCalls[0]).toMatchObject({ url: '/system/health' })
  })

  it('远程上下文：探针 /proxy/<id>/api/health，鉴权路改写 /proxy/<id>/api/system/health', async () => {
    setInstanceContext('inst-abc', true)
    expect(apiUrl('/health')).toBe('/proxy/inst-abc/api/health')
    await systemHealthApi.get({ silent: true })
    expect(h.networkCalls).toHaveLength(1)
    // 拦截器改写清 baseURL 写绝对路径：adapter 层见完整代理路径（两路随当前实例）
    expect(h.networkCalls[0]).toMatchObject({ url: '/proxy/inst-abc/api/system/health' })
  })

  it('远程标记但缺实例 id：apiUrl 回落 /api（同 axios 拦截器守卫）', () => {
    setInstanceContext(null, true)
    expect(apiUrl('/health')).toBe('/api/health')
  })
})
