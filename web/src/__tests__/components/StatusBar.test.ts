import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, ref } from 'vue'
import type { ComponentPublicInstance } from 'vue'

// 状态栏版本徽标二态（P-20261208-2）：buildInfo 缺席渲染灰色 v… 占位（可感知 +
// 点击触发重试）、有值渲染真版本号（点击开弹窗）；has-update 点亮不受影响；
// 占位态点击不置位弹窗只 emit retryVersion（评审必改①防幽灵弹窗）。
// vue-i18n 用 setup.ts 全局 mock（真实 zh 文案直译），断言直对文案。

// HomeVersionModal 换轻桩：真组件拉 VersionPanel（更新检查电路）超测试边界；
// 桩按 show 显隐，供「占位点击不置位弹窗 / 真值点击置位」断言
vi.mock('@/components/home/HomeVersionModal.vue', () => ({
  default: defineComponent({
    props: { show: { type: Boolean, default: false }, buildInfo: { type: Object, default: null } },
    setup: (props) => () => (props.show ? h('div', { class: 'version-overlay-stub' }, 'VERSION-MODAL') : null),
  }),
}))

// useWatchFallback 换桩：真单例自装 window 监听 + meta 能力探测快照请求，超测试边界
vi.mock('@/composables/useWatchFallback', () => ({
  useWatchFallback: () => ({ status: ref(null), refresh: vi.fn(async () => {}) }),
}))

import StatusBar from '@/components/layout/StatusBar.vue'
import { useUpdateCheckStore } from '@/stores/updateCheck'

type StatusBarVue = ComponentPublicInstance & { $emit: (e: string, ...a: unknown[]) => void }

function mountBar(buildInfo: Record<string, string> | null) {
  return mount(StatusBar as unknown as new () => StatusBarVue, {
    props: { buildInfo } as object,
  })
}

const TRUTH_BUILD_INFO = { version: '1.2.3', commit: 'abc', buildTime: 't', goVersion: 'go1.22', platform: 'windows' }

describe('StatusBar 版本徽标二态（P-20261208-2）', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('buildInfo 为 null 渲染灰色占位徽标（v…），真值徽标不渲染', () => {
    const w = mountBar(null)
    const loading = w.find('[data-testid="statusbar-version-loading"]')
    expect(loading.exists()).toBe(true)
    expect(loading.text()).toBe('v…')
    // 占位 title 走 i18n（评审必改③，mock 直译真实 zh 文案）
    expect(loading.attributes('title')).toBe('版本信息加载中，稍后自动重试')
    expect(w.find('[data-testid="statusbar-version"]').exists()).toBe(false)
    // 占位无 has-update 态（更新点亮只在真值态有意义）
    expect(loading.classes()).not.toContain('has-update')
    w.unmount()
  })

  it('buildInfo 有值渲染真版本徽标，占位不渲染', () => {
    const w = mountBar(TRUTH_BUILD_INFO)
    const ver = w.find('[data-testid="statusbar-version"]')
    expect(ver.exists()).toBe(true)
    expect(ver.text()).toContain('v1.2.3')
    expect(w.find('[data-testid="statusbar-version-loading"]').exists()).toBe(false)
    w.unmount()
  })

  it('has-update 点亮不受二态影响：真值态角标点亮，占位态不点亮', async () => {
    const updateCheck = useUpdateCheckStore()
    updateCheck.github = { hasUpdate: true, latestVersion: '2.0.0' }

    const truth = mountBar(TRUTH_BUILD_INFO)
    const ver = truth.find('[data-testid="statusbar-version"]')
    expect(ver.classes()).toContain('has-update')
    expect(ver.find('.update-dot').exists()).toBe(true)
    truth.unmount()

    const loading = mountBar(null)
    expect(loading.find('[data-testid="statusbar-version-loading"]').classes()).not.toContain('has-update')
    expect(loading.find('.update-dot').exists()).toBe(false)
    loading.unmount()
  })

  it('真值态点击置位版本弹窗，不 emit retryVersion', async () => {
    const w = mountBar(TRUTH_BUILD_INFO)
    await w.find('[data-testid="statusbar-version"]').trigger('click')
    expect(w.find('.version-overlay-stub').exists()).toBe(true) // 弹窗桩已显示
    expect(w.emitted('retryVersion')).toBeUndefined()
    w.unmount()
  })

  it('占位态点击只 emit retryVersion 触发重试，不置位弹窗（防幽灵弹窗）', async () => {
    const w = mountBar(null)
    await w.find('[data-testid="statusbar-version-loading"]').trigger('click')
    expect(w.emitted('retryVersion')).toHaveLength(1)
    // 弹窗桩不显示：showVersionModal 未被置位——后台重试成功不会突弹（评审必改①）
    expect(w.find('.version-overlay-stub').exists()).toBe(false)
    w.unmount()
  })
})
