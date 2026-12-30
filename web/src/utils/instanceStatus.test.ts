import { describe, expect, it } from 'vitest'
import type { Instance } from '../stores/instance'
import { getInstanceDisplayName, getInstanceDotColor, getInstanceHost, getInstanceInitial } from './instanceStatus'

// 实例展示辅助（P-20261218-1 自 components/instance/ 迁入 utils——迁入面即入
// utils 覆盖率门槛池，本文件防新迁入函数裸奔）

function inst(partial: Partial<Instance>): Instance {
  return {
    id: 'i1', name: 'build-farm', url: 'https://farm.example.com:8443', isLocal: false,
    status: 'online', createdAt: '', updatedAt: '', ...partial,
  }
}

describe('实例展示辅助 utils/instanceStatus', () => {
  it('getInstanceInitial：本机取本地化文案首字母大写，远程取名称首字母', () => {
    expect(getInstanceInitial(inst({ isLocal: true }))).toBe('本') // zh 'instance.local'='本机'
    expect(getInstanceInitial(inst({ name: 'build-farm' }))).toBe('B')
    expect(getInstanceInitial(inst({ name: 'arm' }))).toBe('A')
  })

  it('getInstanceDisplayName：本机显示本地化文案，远程显示名称', () => {
    expect(getInstanceDisplayName(inst({ isLocal: true }))).toBe('本机')
    expect(getInstanceDisplayName(inst({ name: 'build-farm' }))).toBe('build-farm')
  })

  it('getInstanceDotColor：五态各落对应 CSS 变量', () => {
    expect(getInstanceDotColor(inst({ isLocal: true }))).toBe('var(--instance-local)')
    expect(getInstanceDotColor(inst({ status: 'online' }))).toBe('var(--instance-online)')
    expect(getInstanceDotColor(inst({ status: 'offline' }))).toBe('var(--instance-offline)')
    expect(getInstanceDotColor(inst({ status: 'invalid' }))).toBe('var(--accent-red)')
    expect(getInstanceDotColor(inst({ status: 'unknown' }))).toBe('var(--instance-unknown)')
  })

  it('getInstanceHost：本机用当前页面地址，远程取 URL host，坏 URL 回落原文', () => {
    expect(getInstanceHost(inst({ isLocal: true }))).toBe(window.location.host)
    expect(getInstanceHost(inst({ url: 'https://farm.example.com:8443/path' }))).toBe('farm.example.com:8443')
    expect(getInstanceHost(inst({ url: 'not-a-valid-url' }))).toBe('not-a-valid-url')
  })
})
