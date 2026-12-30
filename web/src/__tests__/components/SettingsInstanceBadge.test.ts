// SettingsInstanceBadge 测试（P-20261213-1 S4）：设置弹窗实例标注——本机上下文
// 零渲染零变化；远程上下文渲染当前实例显示名药丸 + 悬停 title 承载本机/跟随
// 归属说明。store 走 mock 对象（InstanceNotifyOverview.test.ts 同款），i18n 走
// setup.ts 全局 mock（真实 zh 文案 + {instance} 命名插值）。
import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

const storeMock = vi.hoisted(() => ({
  isRemote: false,
  currentInstance: {
    id: 'local', name: 'Local', url: '', isLocal: true, status: 'unknown', createdAt: '', updatedAt: '',
  } as Record<string, unknown>,
}))
vi.mock('@/stores/instance', () => ({ useInstanceStore: () => storeMock }))

import SettingsInstanceBadge from '../../components/settings/SettingsInstanceBadge.vue'

describe('SettingsInstanceBadge（设置弹窗实例标注）', () => {
  it('本机上下文：零渲染', () => {
    storeMock.isRemote = false
    storeMock.currentInstance = {
      id: 'local', name: 'Local', url: '', isLocal: true, status: 'unknown', createdAt: '', updatedAt: '',
    }
    const wrapper = mount(SettingsInstanceBadge)
    expect(wrapper.find('[data-testid="settings-instance-badge"]').exists()).toBe(false)
    expect(wrapper.text()).toBe('')
  })

  it('远程上下文：渲染实例显示名药丸，title 携带归属说明与实例名', () => {
    storeMock.isRemote = true
    storeMock.currentInstance = {
      id: 'inst-9', name: 'wsl-远端', url: 'http://10.0.0.9:9990', isLocal: false,
      status: 'online', createdAt: '', updatedAt: '',
    }
    const wrapper = mount(SettingsInstanceBadge)
    const badge = wrapper.find('[data-testid="settings-instance-badge"]')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toBe('wsl-远端')
    // title = settings.instanceBadgeTip（{instance} 插值）：含实例名与「本机/跟随」说明
    const title = badge.attributes('title') || ''
    expect(title).toContain('当前实例：wsl-远端')
    expect(title).toContain('不随实例切换')
    expect(title).toContain('作用于当前实例')
  })

  it('远程上下文名回落：非本机实例按 name 显示（getInstanceDisplayName 单出口）', () => {
    storeMock.isRemote = true
    storeMock.currentInstance = {
      id: 'i2', name: 'lab-b', url: '', isLocal: false, status: 'offline', createdAt: '', updatedAt: '',
    }
    const wrapper = mount(SettingsInstanceBadge)
    expect(wrapper.find('[data-testid="settings-instance-badge"]').text()).toBe('lab-b')
  })
})
