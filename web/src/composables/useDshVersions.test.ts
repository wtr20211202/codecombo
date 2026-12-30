import { beforeEach, describe, expect, it, vi } from 'vitest'

// ── mock 边界：settingsApi 版本族端点（唯一 I/O 面）+ useI18n（jsdom 无 app
// 实例）+ confirmDialog（仅回退确认路径用）。t 走 key 直通，断言按 key ──
const { dshVersionsMock } = vi.hoisted(() => ({
  dshVersionsMock: vi.fn(),
}))

vi.mock('../api/client', () => ({
  settingsApi: {
    dshVersions: dshVersionsMock,
    dshChangelog: vi.fn(async () => ({ data: [] })),
    dshUpgradePrepare: vi.fn(async () => ({ data: { rollbackVersion: '', canRollback: false } })),
    dshUpgradeInstall: vi.fn(async () => ({ data: { ok: true, output: '' } })),
    dshUpgradeRestart: vi.fn(async () => ({ data: { ok: true } })),
    dshRollback: vi.fn(async () => ({ data: { ok: true, version: '0.1.0' } })),
  },
}))

vi.mock('./useI18n', () => ({
  useI18n: () => ({ t: (k: string, p?: Record<string, unknown>) => (p ? `${k}:${JSON.stringify(p)}` : k) }),
}))

vi.mock('./useDialog', () => ({
  confirmDialog: vi.fn(async () => true),
}))

import { useDshVersions } from './useDshVersions'

/** 版本响应桩（P-20261223-7 缓存形态：fetchedAt/stale 增量字段） */
function verRes(overrides: {
  current?: string
  latest?: string
  versions?: { version: string; date: string }[]
  rollbackVersion?: string
  fetchedAt?: number
  stale?: boolean
} = {}) {
  return {
    data: {
      current: overrides.current ?? '0.1.0',
      latest: overrides.latest ?? '0.2.0',
      versions: overrides.versions ?? [
        { version: '0.1.0', date: '2026-01-01T00:00:00Z' },
        { version: '0.2.0', date: '2026-06-01T00:00:00Z' },
      ],
      rollbackVersion: overrides.rollbackVersion ?? '',
      fetchedAt: overrides.fetchedAt,
      stale: overrides.stale,
    },
  }
}

function makeCtl() {
  const reload = vi.fn(async () => {})
  const ctl = useDshVersions({ reload })
  return { ctl, reload }
}

beforeEach(() => {
  vi.clearAllMocks()
  dshVersionsMock.mockResolvedValue(verRes())
})

describe('useDshVersions 过期补查与 force（P-20261223-7 服务端缓存配套）', () => {
  it('无数据时 openVersions 补查：发一次不带 force 的 versions 请求并落地数据', async () => {
    const { ctl } = makeCtl()
    await ctl.openVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(1)
    expect(dshVersionsMock.mock.calls[0]![0]).toBeUndefined()
    expect(ctl.currentVersion.value).toBe('0.1.0')
    expect(ctl.rollbackVersion.value).toBe('')
    expect(ctl.upError.value).toBe('')
  })

  it('数据新鲜（fetchedAt 在 6h 窗口内）时 openVersions 与错峰触发不再重复请求', async () => {
    const { ctl } = makeCtl()
    await ctl.openVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(1)
    // 错峰触发面（iframe load/8s 兜底）每次进来都调 checkVersions()：新鲜窗口内跳过
    await ctl.checkVersions()
    await ctl.openVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(1)
  })

  it('上次响应带 stale:true：openVersions 补查一次（角标随刷新结果点亮）', async () => {
    dshVersionsMock.mockResolvedValueOnce(verRes({ stale: true }))
    const { ctl } = makeCtl()
    await ctl.checkVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(1)
    await ctl.openVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(2)
    expect(dshVersionsMock.mock.calls[1]![0]).toBeUndefined() // 补查不带 force
  })

  it('fetchedAt 距今超过 6h：openVersions 补查', async () => {
    const sevenHoursAgo = Date.now() - 7 * 60 * 60 * 1000
    dshVersionsMock.mockResolvedValueOnce(verRes({ fetchedAt: sevenHoursAgo }))
    const { ctl } = makeCtl()
    await ctl.checkVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(1)
    await ctl.openVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(2)
  })

  it('响应缺 fetchedAt（旧后端/mock 桩）：以本地接收时点记账，6h 窗口内错峰触发跳过', async () => {
    dshVersionsMock.mockResolvedValueOnce(verRes({ fetchedAt: undefined }))
    const { ctl } = makeCtl()
    await ctl.checkVersions()
    await ctl.checkVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(1)
  })

  it('checkVersions(true) 绕过新鲜窗口：带 force 参数等待新鲜结果', async () => {
    const { ctl } = makeCtl()
    await ctl.openVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(1)
    await ctl.checkVersions(true)
    expect(dshVersionsMock).toHaveBeenCalledTimes(2)
    expect(dshVersionsMock.mock.calls[1]![0]).toEqual({ force: true })
  })

  it('升级成功链：重启成功后的版本检查带 force（角标/弹窗必须反映真实新版本）', async () => {
    const { ctl, reload } = makeCtl()
    await ctl.openVersions() // 先有选中项（startUpgrade 无选中早退）
    expect(ctl.selectedVersion.value).toBe('0.2.0')
    dshVersionsMock.mockClear()
    await ctl.startUpgrade()
    expect(reload).toHaveBeenCalledTimes(1)
    const lastCall = dshVersionsMock.mock.calls.at(-1)
    expect(lastCall).toEqual([{ force: true }])
    // 升级链版本检查成功落地：面板状态复位
    expect(ctl.upState.value).toBe('idle')
    expect(ctl.upError.value).toBe('')
  })

  it('检查失败：upError 落地、verLoading 复位，后续打开弹窗仍会重试', async () => {
    dshVersionsMock.mockRejectedValueOnce({ userMessage: 'npm 挂了' })
    const { ctl } = makeCtl()
    await ctl.openVersions()
    expect(ctl.upError.value).toBe('npm 挂了')
    expect(ctl.verLoading.value).toBe(false)
    // 数据仍为空 → 再开弹窗再补查
    dshVersionsMock.mockResolvedValueOnce(verRes())
    await ctl.openVersions()
    expect(dshVersionsMock).toHaveBeenCalledTimes(2)
    expect(ctl.currentVersion.value).toBe('0.1.0')
  })
})
