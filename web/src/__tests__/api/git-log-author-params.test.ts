import { describe, expect, it, vi } from 'vitest'
import type { AxiosAdapter } from 'axios'

// logApi.getLog author 多值序列化断言（P-20261208-1 评审③）：
// 数组必须输出 author=A&author=B 重复键（Gin c.QueryArray 口径）。axios 默认
// author[]=A 形态服务端读不到——主路径**静默失效**变无过滤，非报错可察，故
// 以真实 axios 分发链 + getUri 还原线上请求形态钉死序列化契约（http-dedupe
// 测试同款 importActual 覆盖 setup.ts 全局 axios mock 的写法）。
const h = vi.hoisted(() => ({
  configs: [] as Array<Record<string, any>>,
}))

vi.mock('axios', async (importOriginal) => {
  const real = await importOriginal<typeof import('axios')>()
  const capturing: AxiosAdapter = async (config) => {
    h.configs.push(config as Record<string, any>)
    return {
      data: JSON.stringify({ data: [] }),
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  return {
    default: {
      ...real.default,
      create: (cfg?: Record<string, unknown>) => real.default.create({ ...cfg, adapter: capturing }),
    },
  }
})

import axios from 'axios'
import { logApi } from '@/api/domains/git'

describe('logApi.getLog author 序列化（P-20261208-1）', () => {
  it('多作者数组 → author=A&author=B 重复键，绝无 author[]= 形态', async () => {
    h.configs.length = 0
    await logApi.getLog('p1', { limit: 100, author: ['Alice', 'dependabot[bot]'] })
    expect(h.configs.length).toBe(1)
    const cfg = h.configs[0]!
    expect(cfg.paramsSerializer).toEqual({ indexes: null })
    const uri = axios.getUri(cfg)
    expect(uri).toContain('author=Alice')
    expect(uri).toContain('author=dependabot%5Bbot%5D')
    // axios 默认形态 author[]= 会被 Gin QueryArray 静默无视（键名不同），必须不出现
    expect(uri).not.toContain('author%5B%5D')
    expect(decodeURIComponent(uri)).not.toContain('author[]')
  })

  it('单作者 string 调用方与标量参数形态不变（向后兼容）', async () => {
    h.configs.length = 0
    await logApi.getLog('p1', { branch: 'main', limit: 50, skip: 100, author: 'Bob' })
    const uri = axios.getUri(h.configs[0]!)
    expect(uri).toContain('author=Bob')
    expect(uri).toContain('branch=main')
    expect(uri).toContain('limit=50')
    expect(uri).toContain('skip=100')
  })
})
