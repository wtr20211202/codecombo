import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ServerLogsSection from '../../components/settings/ServerLogsSection.vue'

// 诊断包导出流程如实反馈（P-20261223-2 S4）组件测试：
// ① running → 常驻等待（已 N 秒）→ 空闲后触发直链 → 轮询到本次 lastRun 成功提示
//    （带字节数/用时）；② 冷却 → 倒计时等待 → 触发；③ lastRun.errCode → 失败
//    提示按类别走 i18n（脱敏英文短文本只作次要详情行缀后）；④ 状态端点不可用
//    （null=旧后端 404 判定）→ 降级现状（直链 + 「已开始」），且全程只探一次；
// ⑤ 等待硬上限到时仍未空闲 → 红色超时提示、不触发注定 409 的直链。
// 断言按 i18n key 不按文案（naiveRuntime t=key 直通 + 插值 JSON 后缀可断言）。
// 404 判定的模块级缓存语义在 __tests__/api/diagnostics-export-status.test.ts。
// naive-ui 走一站式 mock 工厂（message 记录器，NButton 等真值保留）；
// vue-i18n 用 mockVueI18n（key 直通）——文件级 mock 覆盖 setup.ts 全局直译 mock。
vi.mock('naive-ui', async (importOriginal) =>
  (await import('@/__tests__/mocks/naiveRuntime')).mockNaiveUi(await importOriginal()),
)
vi.mock('vue-i18n', async (importOriginal) =>
  (await import('@/__tests__/mocks/naiveRuntime')).mockVueI18n(await importOriginal()),
)
import { messageMock } from '@/__tests__/mocks/naiveRuntime'

const diagApiMock = vi.hoisted(() => ({
  probe: vi.fn(),
  postClientReport: vi.fn(),
  postTerminalEvents: vi.fn(),
  autoSnapshots: vi.fn(),
  exportUrl: vi.fn(() => '/api/system/diagnostics/export?days=3'),
  latestAutoSnapshotUrl: vi.fn(() => '/api/system/diagnostics/auto-snapshots/latest'),
}))
const fetchStatusMock = vi.hoisted(() => vi.fn())
vi.mock('@/api/domains/diagnostics', () => ({
  diagnosticsApi: diagApiMock,
  fetchDiagnosticsExportStatus: fetchStatusMock,
  resetDiagnosticsExportStatusSupport: vi.fn(),
}))

const serverLogApiMock = vi.hoisted(() => ({
  tail: vi.fn(),
  dates: vi.fn(),
}))
vi.mock('@/api/domains/system', () => ({ serverLogApi: serverLogApiMock }))

const copyTextMock = vi.hoisted(() => vi.fn())
vi.mock('@/utils/clipboard', () => ({ copyText: copyTextMock }))

const triggerDirectDownloadMock = vi.hoisted(() => vi.fn())
vi.mock('@/utils/directDownload', () => ({ triggerDirectDownload: triggerDirectDownloadMock }))

const browserDiagMock = vi.hoisted(() => ({
  buildBrowserDiagnosticsPayload: vi.fn(() => ({})),
  buildServerClientReport: vi.fn(() => ({})),
  buildTerminalEventsReport: vi.fn(() => ({})),
  downloadBrowserDiagnostics: vi.fn(() => ({ entries: 3 })),
}))
vi.mock('@/utils/browserDiagnostics', () => browserDiagMock)

vi.mock('@/composables/useAgentFix', () => ({
  useAgentFix: () => ({ handToAgent: vi.fn() }),
}))

function idleStatus(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return { running: false, elapsedMs: 0, cooldownRemainingMs: 0, ...overrides }
}

const tailPayload = {
  date: '2026-12-24', lines: ['line1'], missing: false, masked: false, truncated: false,
}

async function flush(): Promise<void> {
  // flushPromises 内部走 setImmediate（被 fake timers 接管）——fake clock 推进
  // 一毫秒同时排空 microtask 链；两轮保证链上再排的 immediates 亦清空
  await vi.advanceTimersByTimeAsync(1)
  await vi.advanceTimersByTimeAsync(1)
  await flushPromises()
}

async function clickExport(): Promise<void> {
  await wrapper!.find('[data-testid="svclog-diag"]').trigger('click')
  await flush()
}

let wrapper: VueWrapper | null = null

function mountSection(): void {
  wrapper = mount(ServerLogsSection)
}

beforeEach(() => {
  vi.useFakeTimers()
  setActivePinia(createPinia())
  serverLogApiMock.tail.mockReset().mockResolvedValue({ data: tailPayload })
  serverLogApiMock.dates.mockReset().mockResolvedValue({ data: [] })
  diagApiMock.probe.mockReset().mockResolvedValue({ data: null })
  diagApiMock.postClientReport.mockReset().mockResolvedValue({ data: { ok: true } })
  diagApiMock.postTerminalEvents.mockReset().mockResolvedValue({ data: { ok: true } })
  diagApiMock.autoSnapshots.mockReset().mockRejectedValue(new Error('off'))
  fetchStatusMock.mockReset()
  triggerDirectDownloadMock.mockReset()
  browserDiagMock.buildBrowserDiagnosticsPayload.mockClear()
  for (const fn of Object.values(messageMock)) fn.mockClear()
})

afterEach(async () => {
  // 排队中的流程（若用例中途断言失败）先放完，避免 fake timers 残留挂起句柄
  await vi.runAllTimersAsync().catch(() => {})
  wrapper?.unmount()
  wrapper = null
  vi.useRealTimers()
})

describe('ServerLogsSection 导出诊断包流程如实反馈（P-20261223-2）', () => {
  it('running → 常驻等待（已 N 秒）→ 空闲后触发直链 → 本次 lastRun 成功提示', async () => {
    fetchStatusMock
      // ① 导出前查询：闸门被上次导出占用（已进行 5 秒）
      .mockResolvedValueOnce({ running: true, elapsedMs: 5000, cooldownRemainingMs: 0 })
      // ② 等待轮询：空闲（上次运行完结 lastRun=T2）；③ 触发后的轮询：本次运行完结（T3≠T2）
      .mockResolvedValue(idleStatus({ lastRun: { startedAt: 'T3', durationMs: 21000, bytes: 2048, entries: 9 } }))
    fetchStatusMock.mockResolvedValueOnce(idleStatus()) // 覆盖默认链：等待轮询先回空闲无 lastRun
    mountSection()
    await flush()
    await clickExport()
    // 常驻进度提示：上一次导出仍在进行（已 5 秒）——key 与插值参数可断言
    const progress = wrapper!.find('[data-testid="svclog-diag-progress"]')
    expect(progress.exists()).toBe(true)
    expect(progress.text()).toContain('monitor.serverLog.diagWaitingRunning')
    expect(progress.text()).toContain('"n":5')
    // 等待期间不触发直链
    expect(triggerDirectDownloadMock).not.toHaveBeenCalled()
    // 2s 轮询一跳 → 空闲 → 触发直链 → 本次运行结局轮询（再一跳）
    await vi.advanceTimersByTimeAsync(2100)
    await flush()
    expect(triggerDirectDownloadMock).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(2100)
    await flush()
    // 成功提示带字节数与用时（diagDone key + {size}/{seconds} 插值）
    expect(messageMock.success).toHaveBeenCalledTimes(1)
    const doneArg = String(messageMock.success.mock.calls[0][0])
    expect(doneArg).toContain('monitor.serverLog.diagDone')
    expect(doneArg).toContain('"seconds":21')
    expect(doneArg).toContain('"size":"2.0 KB"')
    // 流程收尾：进度清空、busy 复位
    expect(wrapper!.find('[data-testid="svclog-diag-progress"]').exists()).toBe(false)
    expect(wrapper!.find('[data-testid="svclog-diag"]').classes().join(' ')).not.toContain('n-button--loading')
  })

  it('冷却 → 倒计时等待 → 空闲后触发直链 → 成功提示', async () => {
    fetchStatusMock
      .mockResolvedValueOnce(idleStatus({ cooldownRemainingMs: 8000 })) // 导出前查询：冷却中
      .mockResolvedValueOnce(idleStatus()) // 冷却睡醒复查：空闲（无 lastRun）
      .mockResolvedValue(idleStatus({ lastRun: { startedAt: 'T4', durationMs: 9000, bytes: 1024, entries: 4 } }))
    mountSection()
    await flush()
    await clickExport()
    const progress = wrapper!.find('[data-testid="svclog-diag-progress"]')
    expect(progress.text()).toContain('monitor.serverLog.diagWaitingCooldown')
    expect(progress.text()).toContain('"n":8')
    expect(triggerDirectDownloadMock).not.toHaveBeenCalled()
    // 睡过冷却（+250ms 余量）→ 复查空闲 → 触发 → 结局轮询
    await vi.advanceTimersByTimeAsync(8300)
    await flush()
    expect(triggerDirectDownloadMock).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(2100)
    await flush()
    expect(messageMock.success).toHaveBeenCalledTimes(1)
    expect(String(messageMock.success.mock.calls[0][0])).toContain('monitor.serverLog.diagDone')
  })

  it('lastRun.errCode → 失败提示按类别走 i18n，脱敏 errMsg 只作次要详情行', async () => {
    fetchStatusMock
      .mockResolvedValueOnce(idleStatus()) // 导出前查询：空闲（无 lastRun）
      .mockResolvedValue(idleStatus({
        lastRun: {
          startedAt: 'T2', durationMs: 3000, bytes: 0, entries: 0,
          errCode: 'write_failed', errMsg: 'write tcp 127.0.0.1:9: broken pipe',
        },
      }))
    mountSection()
    await flush()
    await clickExport()
    expect(triggerDirectDownloadMock).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(2100)
    await flush()
    expect(messageMock.error).toHaveBeenCalledTimes(1)
    const errArg = String(messageMock.error.mock.calls[0][0])
    // 主文案按 errCode 类别映射 i18n 键（write_failed），英文短文本作次要详情行缀后
    expect(errArg).toContain('monitor.serverLog.diagFailedWrite')
    expect(errArg).toContain('write tcp 127.0.0.1:9: broken pipe')
    expect(messageMock.success).not.toHaveBeenCalled()
  })

  it('状态端点不可用（旧后端 404 判定 null）→ 降级现状：直链 + 已开始提示，全程只探一次', async () => {
    fetchStatusMock.mockResolvedValue(null)
    diagApiMock.probe.mockResolvedValue({ data: { totals: { includedBytes: 2048, packedFiles: 7 } } })
    mountSection()
    await flush()
    await clickExport()
    expect(triggerDirectDownloadMock).toHaveBeenCalledTimes(1)
    expect(messageMock.success).toHaveBeenCalledTimes(1)
    expect(String(messageMock.success.mock.calls[0][0])).toContain('monitor.serverLog.diagStarted')
    // 降级后无轮询无结局提示——整个流程只探一次状态
    expect(fetchStatusMock).toHaveBeenCalledTimes(1)
    expect(messageMock.error).not.toHaveBeenCalled()
    expect(wrapper!.find('[data-testid="svclog-diag-progress"]').exists()).toBe(false)
  })

  it('等待硬上限到时仍未空闲 → 红色超时提示、不触发注定 409 的直链', async () => {
    fetchStatusMock.mockResolvedValue({ running: true, elapsedMs: 90000, cooldownRemainingMs: 0 })
    mountSection()
    await flush()
    await clickExport()
    expect(triggerDirectDownloadMock).not.toHaveBeenCalled()
    // 硬上限 = 2×20s + 30s = 70s：连续推进 40×2.1s 覆盖上限
    for (let i = 0; i < 40; i++) {
      await vi.advanceTimersByTimeAsync(2100)
    }
    await flush()
    expect(messageMock.error).toHaveBeenCalledTimes(1)
    expect(String(messageMock.error.mock.calls[0][0])).toContain('monitor.serverLog.diagWaitTimeout')
    expect(triggerDirectDownloadMock).not.toHaveBeenCalled()
    expect(messageMock.success).not.toHaveBeenCalled()
  })
})
