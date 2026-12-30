import { describe, it, expect, vi, beforeEach } from 'vitest'

// API 层 mock：本模块是布局恢复存在性核实的唯一 API 触点——回归锚在此
// 字面断言「零 file-policy/file 请求」（打开链 404 的请求源头），核实只走
// 恒 200 的 filesExists 批量端点
vi.mock('@/api/client', () => ({
  projectApi: {
    filesExists: vi.fn().mockResolvedValue({ data: {} }),
    filePolicy: vi.fn(),
    readFile: vi.fn(),
  },
}))

import { projectApi } from '@/api/client'
import { createLayoutFileFilter, LAYOUT_EXISTS_PROBE_MAX } from '@/composables/useLayoutFileFilter'

function makeFilter(project?: { valid?: boolean } | null) {
  return createLayoutFileFilter({
    currentProjectId: () => (project === undefined ? '' : 'p1'),
    currentProject: () => project,
  })
}

// mock 是模块级单例：逐用例清调用账（跨用例串账会假红「不该调用却已调用」）
beforeEach(() => {
  vi.mocked(projectApi.filesExists).mockClear()
  vi.mocked(projectApi.filePolicy).mockClear()
  vi.mocked(projectApi.readFile).mockClear()
})

// P-20261213-1 定向修复：恢复清单含缺失路径时零 file-policy/file 请求、
// 该条目被剔除、其余条目照常返回——网络级兜底由 e2e instance-switch-regression
// 的 response 监听全量断言，此处钉打开链 API 面零触达
describe('useLayoutFileFilter 布局恢复存在性核实', () => {
  it('回归锚：缺失路径被剔除、存活条目保序保留、全程零 filePolicy/readFile 请求', async () => {
    vi.mocked(projectApi.filesExists).mockResolvedValueOnce({
      data: { 'alive-a.ts': true, 'dead-b.ts': false, 'dir/alive-c.ts': true },
    })
    const filter = makeFilter({ valid: true })
    const out = await filter(['alive-a.ts', 'dead-b.ts', 'dir/alive-c.ts'])
    expect(out).toEqual(['alive-a.ts', 'dir/alive-c.ts'])
    // 核实本身：一次批量 200 端点（项目维度 + 打开清单原样下发）
    expect(projectApi.filesExists).toHaveBeenCalledTimes(1)
    expect(projectApi.filesExists).toHaveBeenCalledWith('p1', ['alive-a.ts', 'dead-b.ts', 'dir/alive-c.ts'])
    // 打开链零触达：filePolicy/readFile 一次都不发（历史缺陷即这两个端点的 404）
    expect(projectApi.filePolicy).not.toHaveBeenCalled()
    expect(projectApi.readFile).not.toHaveBeenCalled()
  })

  it('远程伪路径跳过核实原样保留（不送项目端点）', async () => {
    vi.mocked(projectApi.filesExists).mockResolvedValueOnce({ data: { 'a.ts': true } })
    const filter = makeFilter({ valid: true })
    const out = await filter(['remote:h1:/etc/app.conf', 'a.ts'])
    expect(out).toEqual(['remote:h1:/etc/app.conf', 'a.ts'])
    expect(projectApi.filesExists).toHaveBeenCalledWith('p1', ['a.ts'])
  })

  it('项目路径失效（valid=false）整段跳过——项目不可达 ≠ 文件被删，绝不借此清布局', async () => {
    const filter = makeFilter({ valid: false })
    const paths = ['a.ts', 'b.ts']
    expect(await filter(paths)).toBe(paths)
    expect(projectApi.filesExists).not.toHaveBeenCalled()
  })

  it('无选中项目跳过；响应缺 data 键保守保留全量', async () => {
    const none = makeFilter(undefined)
    const paths = ['a.ts']
    expect(await none(paths)).toBe(paths)
    expect(projectApi.filesExists).not.toHaveBeenCalled()

    vi.mocked(projectApi.filesExists).mockResolvedValueOnce(undefined as unknown as { data: Record<string, boolean> })
    const filter = makeFilter({ valid: true })
    expect(await filter(['x.ts'])).toEqual(['x.ts'])
  })

  it('端点失败（旧版本子实例无此路由等）保守返回全量原样', async () => {
    vi.mocked(projectApi.filesExists).mockRejectedValueOnce(new Error('404 route'))
    const filter = makeFilter({ valid: true })
    const paths = ['a.ts', 'gone.ts']
    expect(await filter(paths)).toBe(paths)
  })

  it('超上限截尾：截尾部分未核实原样保留（只剔被核实判假的条目）', async () => {
    const many = Array.from({ length: LAYOUT_EXISTS_PROBE_MAX + 5 }, (_, i) => `f${i}.ts`)
    vi.mocked(projectApi.filesExists).mockResolvedValueOnce({
      data: { 'f0.ts': false, ...Object.fromEntries(many.slice(1, LAYOUT_EXISTS_PROBE_MAX).map(p => [p, true])) },
    })
    const filter = makeFilter({ valid: true })
    const out = await filter(many)
    // f0 被核实判假剔除；截尾的 5 条未核实原样保留
    expect(out).toHaveLength(many.length - 1)
    expect(out).not.toContain('f0.ts')
    expect(projectApi.filesExists).toHaveBeenCalledWith('p1', many.slice(0, LAYOUT_EXISTS_PROBE_MAX))
  })
})
