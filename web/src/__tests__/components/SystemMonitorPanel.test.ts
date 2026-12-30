import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import SystemMonitorPanel from '../../components/settings/SystemMonitorPanel.vue'
import zhCN from '../../locales/zh-CN'
import enUS from '../../locales/en-US'

// 系统监控面板组件测试（P-20261212-1）：RSS 卡取 rssMB；整机内存卡渲染
// level/pct；鉴权路失败旧卡不受影响且 60s 不重试；inactive 不发请求、激活
// 即刷并清空样本；实例切换清样本；远程上下文两路 URL 随当前实例
//（鉴权路 axios 改写的 URL 断言在 __tests__/api/http-context-url.test.ts）。
const fetchMock = vi.hoisted(() => vi.fn())
const healthApiMock = vi.hoisted(() => ({ get: vi.fn() }))

vi.mock('../../api/domains/system', () => ({
  systemHealthApi: healthApiMock,
}))

// 实例 store mock：reactive 包装（Pinia 对 store 上的 ref 做解包——面板
// watch(() => store.currentInstanceId) 读的是解包后的字符串，mock 需同形）
vi.mock('../../stores/instance', async () => {
  const { reactive } = await import('vue')
  const store = reactive({ currentInstanceId: 'local' })
  return { useInstanceStore: () => store }
})

// 不 mock api/http：apiUrl/setInstanceContext 走真模块（URL 断言才有效）
import { setInstanceContext } from '../../api/http'
import { useInstanceStore } from '../../stores/instance'

const healthPayload = {
  status: 'ok',
  memory: { heapAllocMB: 50, sysMB: 1000, numGC: 3 },
  process: { goroutines: 10, uptimeSeconds: 120 },
  checks: {},
  disk: { volumes: [{ role: 'data', path: '/data', usedMB: 1, totalMB: 10, usedPercent: 42, level: 'ok' }] },
}

const resourcesPayload = {
  uptime: 1, heapAlloc: 1, goroutines: 1, wsClients: 0,
  auditWriteFails: 0, auditLastWriteFail: '',
  gitRunning: 0, gitWaiting: 0, gitWaitingPeak: 0,
  resources: {
    process: { rssMB: 36.5, privateMB: 20 },
    machine: { totalMB: 16000, availableMB: 12000, usedMB: 4000, usedPercent: 25, level: 'ok' },
    sampledAt: '2026-12-19T00:00:00Z',
  },
}

async function flush(): Promise<void> {
  await flushPromises()
  await flushPromises()
}

let wrapper: VueWrapper | null = null

function mountPanel(props: { active?: boolean } = {}) {
  wrapper = mount(SystemMonitorPanel, { props })
  return wrapper
}

beforeEach(() => {
  vi.stubGlobal('fetch', fetchMock)
  fetchMock.mockReset()
  healthApiMock.get.mockReset()
  fetchMock.mockResolvedValue({ ok: true, json: async () => healthPayload })
  healthApiMock.get.mockResolvedValue(resourcesPayload)
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  ;(useInstanceStore() as unknown as { currentInstanceId: string }).currentInstanceId = 'local'
  setInstanceContext(null, false)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('SystemMonitorPanel 两路数据源（P-20261212-1）', () => {
  it('RSS 卡取 resources.process.rssMB，Sys 申请总量进悬停提示', async () => {
    const w = mountPanel()
    await flush()
    const items = w.findAll('.sysmon-item')
    const rssItem = items.find(i => i.text().includes('进程常驻内存'))
    expect(rssItem).toBeTruthy()
    expect(rssItem!.find('.sysmon-value').text()).toBe('36.5 MB')
    // 悬停提示：预留总量（Sys 1000MB）+ Windows 私有提交
    expect(rssItem!.attributes('title')).toContain('1000 MB')
    expect(rssItem!.attributes('title')).toContain('20 MB')
  })

  it('整机内存卡渲染 level/pct 水位条（独立 .sysmon-memory 根类）', async () => {
    const w = mountPanel()
    await flush()
    const card = w.find('[data-testid="sysmon-memory"]')
    expect(card.exists()).toBe(true)
    const row = card.find('.sysmon-memory-row')
    expect(row.exists()).toBe(true)
    expect(row.attributes('data-level')).toBe('ok')
    expect(card.find('.sysmon-memory-pct').text()).toBe('25.0%')
    expect(card.find('.sysmon-memory-fill').attributes('style')).toContain('25%')
  })

  it('resources 缺席（旧服务端/平台不支持）：两卡显「—」不出条，旧卡照常', async () => {
    healthApiMock.get.mockResolvedValue({ ...resourcesPayload, resources: null })
    const w = mountPanel()
    await flush()
    const card = w.find('[data-testid="sysmon-memory"]')
    expect(card.find('.sysmon-memory-row').exists()).toBe(false)
    expect(card.find('.sysmon-memory-empty').text()).toBe('—')
    const items = w.findAll('.sysmon-item')
    const rssItem = items.find(i => i.text().includes('进程常驻内存'))
    expect(rssItem!.find('.sysmon-value').text()).toBe('—')
    // 旧卡零回归：存活堆照常显示
    const heapItem = items.find(i => i.text().includes('存活堆内存'))
    expect(heapItem!.find('.sysmon-value').text()).toBe('50 MB')
  })

  it('鉴权路失败：只让新卡显「—」，不翻「服务不可达」，60s 内不重试', async () => {
    healthApiMock.get.mockRejectedValue(new Error('boom'))
    const w = mountPanel()
    await flush()
    expect(w.find('.sysmon-status').text()).toBe('服务正常') // 公开探针成功
    expect(w.find('[data-testid="sysmon-memory"]').find('.sysmon-memory-empty').exists()).toBe(true)
    // 旧卡不受影响
    expect(w.findAll('.sysmon-item').find(i => i.text().includes('存活堆内存'))!.find('.sysmon-value').text()).toBe('50 MB')

    // 60s 退避：同一次挂载内再次刷新不再发起鉴权请求
    const callsAfterFail = healthApiMock.get.mock.calls.length
    await w.find('.sysmon-toolbar button').trigger('click')
    await flush()
    expect(healthApiMock.get.mock.calls.length).toBe(callsAfterFail)
  })

  it('鉴权路失败后：退避只作用于同一次挂载，重新打开面板即恢复', async () => {
    healthApiMock.get.mockRejectedValueOnce(new Error('boom'))
    const w = mountPanel()
    await flush()
    expect(w.find('[data-testid="sysmon-memory"]').find('.sysmon-memory-empty').exists()).toBe(true)
    w.unmount()
    wrapper = null
    // 重新挂载 = 新面板实例（退避是组件内状态）：恢复读数
    const w2 = mountPanel()
    await flush()
    expect(w2.find('[data-testid="sysmon-memory"]').find('.sysmon-memory-row').exists()).toBe(true)
  })

  it('inactive 不发请求；激活即刷（两路）', async () => {
    const w = mountPanel({ active: false })
    await flush()
    expect(fetchMock).not.toHaveBeenCalled()
    expect(healthApiMock.get).not.toHaveBeenCalled()
    await w.setProps({ active: true })
    await flush()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(healthApiMock.get).toHaveBeenCalledTimes(1)
    expect(fetchMock.mock.calls[0][0]).toBe('/api/health')
  })

  it('切回监控分区清空趋势样本（跨停采时段样本相连会失真）', async () => {
    const w = mountPanel()
    await flush()
    // 只有一点时趋势是占位；手动刷新补到两点出现折线
    await w.find('.sysmon-toolbar button').trigger('click')
    await flush()
    expect(w.findAll('.trend-line')).toHaveLength(2) // 趋势线恒两条
    await w.setProps({ active: false })
    await w.setProps({ active: true })
    await flush()
    // 样本已清：回到占位态
    expect(w.find('.sysmon-trend-empty').exists()).toBe(true)
  })

  it('实例切换清空趋势样本并立即刷新新实例', async () => {
    setInstanceContext('inst-a', true)
    const w = mountPanel()
    await flush()
    await w.find('.sysmon-toolbar button').trigger('click')
    await flush()
    expect(w.findAll('.trend-line')).toHaveLength(2)
    const callsBefore = fetchMock.mock.calls.length

    // 实例切换双态：store（清样本 watcher 消费）+ http.ts 上下文（apiUrl 分派），
    // 真实切换由 stores/instance.selectInstance 同时设置——测试同形
    ;(useInstanceStore() as unknown as { currentInstanceId: string }).currentInstanceId = 'inst-b'
    setInstanceContext('inst-b', true)
    await flush()
    // 样本清空 + 立即刷新新实例上下文
    expect(w.find('.sysmon-trend-empty').exists()).toBe(true)
    expect(fetchMock.mock.calls.length).toBe(callsBefore + 1)
    expect(fetchMock.mock.calls.at(-1)![0]).toBe('/proxy/inst-b/api/health')
  })

  it('远程上下文：公开探针 URL 随当前实例（本机维持 /api/health）', async () => {
    setInstanceContext('inst-abc', true)
    const w = mountPanel()
    await flush()
    expect(fetchMock.mock.calls[0][0]).toBe('/proxy/inst-abc/api/health')
    // 鉴权路自身走 axios 拦截器（URL 断言见 http-context-url.test.ts），这里
    // 断言调用发生且带 silent
    expect(healthApiMock.get).toHaveBeenCalledWith(expect.objectContaining({ silent: true }))
  })
})

describe('通知键语言包存在性（P-20261212-1 两头钉死：Go 字面量 + 语言包）', () => {
  function dig(obj: Record<string, unknown>, path: string): unknown {
    return path.split('.').reduce<unknown>((acc, k) => (acc && typeof acc === 'object' ? (acc as Record<string, unknown>)[k] : undefined), obj)
  }
  const keys = [
    'monitor.memory.title',
    'monitor.memory.hint',
    'monitor.memory.notify.warn',
    'monitor.memory.notify.crit',
    'monitor.memory.notify.warnBody',
    'monitor.memory.notify.critBody',
    'monitor.rssMem',
    'monitor.rssMemHint',
    'monitor.trendRss',
  ]

  it('zh-CN 与 en-US 都存在整组键（check:i18n 只查静态引用，双漏仍绿——此测试兜住）', () => {
    for (const k of keys) {
      expect(dig(zhCN as unknown as Record<string, unknown>, k), `zh-CN missing ${k}`).toBeTruthy()
      expect(dig(enUS as unknown as Record<string, unknown>, k), `en-US missing ${k}`).toBeTruthy()
    }
  })

  it('旧键已删（sysMem/sysMemHint/trendSys 仅被本案替换）', () => {
    for (const k of ['monitor.sysMem', 'monitor.sysMemHint', 'monitor.trendSys']) {
      expect(dig(zhCN as unknown as Record<string, unknown>, k)).toBeUndefined()
      expect(dig(enUS as unknown as Record<string, unknown>, k)).toBeUndefined()
    }
  })
})
