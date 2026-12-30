// getDeployWSUrl 测试（P-20261213-1 S2）：部署进度 WS 随当前实例——本机
// /ws/deploy/<id> 原样；远程上下文落 /ws/proxy/<id>/deploy/<id>（与部署 REST
// 的实例改写同语义，否则远程发起的部署进度永久失联）。先例形态同
// getTerminalWsUrl / getNotificationWsUrl（jsdom location 由 setup 配置）。
import { afterEach, describe, expect, it } from 'vitest'
import { getDeployWSUrl } from '@/api/domains/deploy'
import { setInstanceContext } from '@/api/http'

afterEach(() => {
  setInstanceContext(null, false)
})

describe('getDeployWSUrl（部署进度 WS 随当前实例）', () => {
  it('本机上下文：/ws/deploy/<taskId> 逐字原样', () => {
    setInstanceContext(null, false)
    const url = getDeployWSUrl('t-1')
    expect(url).toMatch(/^ws:\/\//)
    expect(url).toContain('/ws/deploy/t-1')
    setInstanceContext('local', false)
    expect(getDeployWSUrl('t-1')).toContain('/ws/deploy/t-1')
  })

  it('远程上下文：落 /ws/proxy/<id>/deploy/<taskId>（代理转发与终端/通知 WS 同链路）', () => {
    setInstanceContext('inst-9', true)
    const url = getDeployWSUrl('t-1')
    expect(url).toMatch(/^ws:\/\//)
    expect(url).toContain('/ws/proxy/inst-9/deploy/t-1')
    expect(url).not.toContain('/ws/deploy/')
  })

  it('远程标记但缺实例 id：回落本机路径（不可构造代理 URL，同 axios 拦截器守卫）', () => {
    setInstanceContext(null, true)
    expect(getDeployWSUrl('t-1')).toContain('/ws/deploy/t-1')
  })
})
