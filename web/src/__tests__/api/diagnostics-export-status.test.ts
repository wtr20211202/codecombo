import { describe, it, expect, vi, beforeEach } from 'vitest'
import { AppError } from '../../api/error-types'
import {
  fetchDiagnosticsExportStatus,
  resetDiagnosticsExportStatusSupport,
} from '../../api/domains/diagnostics'

// 导出状态端点支持判定缓存（P-20261223-2 S4）：旧后端 404 → 会话内（按实例
// 基址分桶）缓存判定一次，调用方不再每次导出多一跳；非 404 失败（网络抖动
// 等）不缓存——下次导出再探。组件层只观察「null=降级」，缓存语义在这里单测。

const getMock = vi.hoisted(() => vi.fn())

vi.mock('../../api/http', () => ({
  default: { get: getMock },
}))

// 实例上下文桩：本机基址（远程 /proxy/<id>/api 分桶由基址键天然区分）
vi.mock('../../utils/directDownload', () => ({
  instanceApiBase: () => '/api',
}))

function notFound(): AppError {
  return new AppError('notFound', 'not found', 404, '/api/system/diagnostics/export/status', 'GET')
}

const statusPayload = {
  running: false,
  elapsedMs: 0,
  cooldownRemainingMs: 0,
  lastRun: { startedAt: '2026-12-24T00:00:00Z', durationMs: 21000, bytes: 42, entries: 9 },
}

beforeEach(() => {
  resetDiagnosticsExportStatusSupport()
  getMock.mockReset()
})

describe('fetchDiagnosticsExportStatus 支持判定缓存（P-20261223-2）', () => {
  it('404 → 返回 null 并缓存判定；同基址第二次调用不再发请求（不每次多一跳）', async () => {
    getMock.mockRejectedValueOnce(notFound())
    expect(await fetchDiagnosticsExportStatus()).toBeNull()
    expect(getMock).toHaveBeenCalledTimes(1)
    expect(await fetchDiagnosticsExportStatus()).toBeNull()
    expect(getMock).toHaveBeenCalledTimes(1)
  })

  it('200 → 返回 data 状态体；支持态不缓存查询本身（每次导出都拿最新状态）', async () => {
    getMock.mockResolvedValue({ data: statusPayload })
    expect(await fetchDiagnosticsExportStatus()).toEqual(statusPayload)
    expect(await fetchDiagnosticsExportStatus()).toEqual(statusPayload)
    expect(getMock).toHaveBeenCalledTimes(2)
  })

  it('非 404 失败（网络抖动/500）→ 返回 null 但不缓存，下次导出再探', async () => {
    getMock.mockRejectedValueOnce(new AppError('server', 'boom', 500, '/api/system/diagnostics/export/status', 'GET'))
    expect(await fetchDiagnosticsExportStatus()).toBeNull()
    getMock.mockResolvedValue({ data: statusPayload })
    expect(await fetchDiagnosticsExportStatus()).toEqual(statusPayload)
    expect(getMock).toHaveBeenCalledTimes(2)
  })
})
