// useServerPathSep 测试（P-20261213-1 S3 伴生必改项）：路径分隔符按当前实例
// 上下文缓存——/browse 解除本机固定后，远程上下文浏览列的是对端盘，选中拼接
// 必须用对端分隔符（Windows 本机 + Linux 远端拼 `/home/x\` 即此修法）。钉四件事：
// 远程取对端 platform、切实例切换分隔符不串键、失败不缓存下次重试、同实例只拉一次。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'

// settingsApi / instanceFetch 都是模块级依赖：直接 mock 模块（真实 http.ts 的
// setInstanceContext 用作注入口，directDownload.test.ts 同款形态）
const { settingsGetMock, instanceFetchMock } = vi.hoisted(() => ({
  settingsGetMock: vi.fn(),
  instanceFetchMock: vi.fn(),
}))
vi.mock('@/api/domains/system', () => ({
  settingsApi: { get: settingsGetMock },
}))
vi.mock('@/api/instanceFetch', () => ({
  instanceFetch: instanceFetchMock,
}))

import { serverPathSep } from '@/composables/useServerPathSep'
import { setInstanceContext } from '@/api/http'

afterEach(() => {
  setInstanceContext(null, false)
  vi.clearAllMocks()
})

describe('serverPathSep（按当前实例缓存）', () => {
  beforeEach(() => {
    settingsGetMock.mockReset()
    instanceFetchMock.mockReset()
  })

  it('本机上下文：沿用 settingsApi 读 platform，win32 → 反斜杠', async () => {
    setInstanceContext(null, false)
    settingsGetMock.mockResolvedValue({ data: { platform: 'win32/amd64' } })
    expect(serverPathSep()).toBe('/') // 首帧同步回退（拉取在途）
    await flushPromises()
    expect(serverPathSep()).toBe('\\')
    expect(settingsGetMock).toHaveBeenCalledTimes(1)
    expect(instanceFetchMock).not.toHaveBeenCalled()
  })

  it('远程上下文：经 instanceFetch 读对端 /settings 的 platform（linux → /）', async () => {
    setInstanceContext('inst-9', true)
    instanceFetchMock.mockResolvedValue({ data: { platform: 'linux/amd64' } })
    serverPathSep() // 触发拉取
    await flushPromises()
    expect(instanceFetchMock).toHaveBeenCalledWith('inst-9', 'GET', '/settings')
    expect(settingsGetMock).not.toHaveBeenCalled()
    expect(serverPathSep()).toBe('/')
  })

  it('Windows 远端：取到对端 platform 后回落短窗结束，拼接用反斜杠', async () => {
    setInstanceContext('inst-win', true)
    instanceFetchMock.mockResolvedValue({ data: { platform: 'windows/amd64' } })
    expect(serverPathSep()).toBe('/') // 首帧短窗（任务书如实登记的边界）
    await flushPromises()
    expect(serverPathSep()).toBe('\\')
  })

  it('切实例不串键：实例 A（win）与实例 B（linux）各自归档，切回 A 命中缓存', async () => {
    instanceFetchMock.mockImplementation(async (_id: string) => {
      if (_id === 'inst-a') return { data: { platform: 'windows' } }
      return { data: { platform: 'linux' } }
    })
    setInstanceContext('inst-a', true)
    expect(serverPathSep()).toBe('/')
    await flushPromises()
    expect(serverPathSep()).toBe('\\')

    setInstanceContext('inst-b', true)
    expect(serverPathSep()).toBe('/') // B 未取到，同步回退（不吃 A 的缓存）
    await flushPromises()
    expect(serverPathSep()).toBe('/')

    setInstanceContext('inst-a', true)
    expect(serverPathSep()).toBe('\\') // A 命中已归档值，零新请求
    expect(instanceFetchMock).toHaveBeenCalledTimes(2)
  })

  it('同实例在途只发一次：并发取值合并为一次 /settings', async () => {
    setInstanceContext('inst-once', true)
    let resolveFetch!: (v: unknown) => void
    instanceFetchMock.mockImplementation(() => new Promise((res) => { resolveFetch = res }))
    expect(serverPathSep()).toBe('/')
    expect(serverPathSep()).toBe('/')
    await flushPromises()
    resolveFetch({ data: { platform: 'linux' } })
    await flushPromises()
    expect(instanceFetchMock).toHaveBeenCalledTimes(1)
    expect(serverPathSep()).toBe('/')
  })

  it('失败不缓存：对端拉取失败回落 /，下次调用重试成功后取真值', async () => {
    setInstanceContext('inst-fail', true)
    instanceFetchMock.mockRejectedValueOnce(new Error('offline'))
    expect(serverPathSep()).toBe('/') // 触发拉取 #1（将失败）
    await flushPromises()
    expect(instanceFetchMock).toHaveBeenCalledTimes(1)
    // 失败未写缓存：下一次调用重新发起（重试 #2 仍失败，继续回落）
    instanceFetchMock.mockRejectedValueOnce(new Error('still offline'))
    expect(serverPathSep()).toBe('/') // 触发拉取 #2
    await flushPromises()
    expect(instanceFetchMock).toHaveBeenCalledTimes(2)
    // 重试 #3 成功后取到真值（下一次调用触发 #3，mock 先排队——失败后每次
    // 调用都会发起重试，排队顺序必须走在触发调用之前）
    instanceFetchMock.mockResolvedValueOnce({ data: { platform: 'windows' } })
    expect(serverPathSep()).toBe('/') // 触发拉取 #3（在途，同步仍回退）
    await flushPromises()
    expect(serverPathSep()).toBe('\\')
    expect(instanceFetchMock).toHaveBeenCalledTimes(3)
  })
})
