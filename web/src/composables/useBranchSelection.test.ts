import { beforeEach, describe, expect, it, vi } from 'vitest'

// API 域 mock：fetchBranchesAndTags 走 branchApi.list + projectApi.tags（唯一外部依赖）
vi.mock('../api/client', () => ({
  branchApi: { list: vi.fn() },
  projectApi: { tags: vi.fn() },
}))

import { branchApi, projectApi } from '../api/client'
import { useBranchSelection } from './useBranchSelection'

const mockedBranchList = vi.mocked(branchApi.list)
const mockedTags = vi.mocked(projectApi.tags)

/** 分支/标签清单桩：main=当前分支，feature=本地分支，origin/dev=远程，v1=标签 */
function stubRepo(options: { current?: string } = {}) {
  const current = options.current ?? 'main'
  mockedBranchList.mockResolvedValue({
    data: [
      { name: 'main', isCurrent: current === 'main', isRemote: false },
      { name: 'feature', isCurrent: current === 'feature', isRemote: false },
      { name: 'origin/dev', isCurrent: false, isRemote: true },
    ],
  } as any)
  mockedTags.mockResolvedValue({ data: [{ name: 'v1' }] } as any)
}

function setup(selectedBranch = () => '') {
  const fetchLog = vi.fn(async () => {})
  const sel = useBranchSelection({
    currentProjectId: () => 'p1',
    fetchLog,
    selectedBranch,
  })
  return { sel, fetchLog }
}

beforeEach(() => {
  vi.resetAllMocks()
  stubRepo()
})

// 挂载归一守卫（P-20261130-1-S3）：收敛在 fetchBranchesAndTags 内部——外部传入
// 的选中分支在新拉取选项中合法则沿用（ConflictView/CommitsPanel v-if/v-else 互斥
// 重挂载/切项目/宿主 refresh 三入口共享本函数），空或非法（其他项目残留）才归一
// 当前分支，保留防串写守卫本意
describe('useBranchSelection 挂载归一守卫（P-20261130-1-S3）', () => {
  it('selectedBranch 合法：拉取后沿用外部选中值，不被归一为当前分支', async () => {
    const { sel } = setup(() => 'feature')
    await sel.fetchBranchesAndTags()
    expect(sel.internalBranch.value).toBe('feature')
    expect(sel.branchOptions.value.length).toBeGreaterThan(0)
  })

  it('selectedBranch 为空：归一为当前分支（挂载默认语义不变）', async () => {
    const { sel } = setup(() => '')
    await sel.fetchBranchesAndTags()
    expect(sel.internalBranch.value).toBe('main')
  })

  it('selectedBranch 非法（其他项目残留）：丢弃并归一当前分支（防串写守卫本意）', async () => {
    const { sel } = setup(() => 'stale-from-other-project')
    await sel.fetchBranchesAndTags()
    expect(sel.internalBranch.value).toBe('main')
  })

  it('selectedBranch 指向标签选项（tags/v1）：合法沿用（分支/标签同一选项面）', async () => {
    const { sel } = setup(() => 'tags/v1')
    await sel.fetchBranchesAndTags()
    expect(sel.internalBranch.value).toBe('tags/v1')
  })

  it('watch 非 immediate：挂载期不消费已有值（时序语义不变），后续变化经校验后采纳', async () => {
    // 挂载期 selectedBranch 尚为空 → 归一当前分支；随后外部（uiState 恢复/树点击）
    // 给出合法值 → watch 消费并触发 fetchLog
    let external = ''
    const { sel, fetchLog } = setup(() => external)
    await sel.fetchBranchesAndTags()
    expect(sel.internalBranch.value).toBe('main')
    expect(fetchLog).not.toHaveBeenCalled()
    external = 'feature'
    await sel.handleBranchChange('origin/dev')
    expect(sel.internalBranch.value).toBe('origin/dev')
    expect(fetchLog).toHaveBeenCalledTimes(1)
  })
})
