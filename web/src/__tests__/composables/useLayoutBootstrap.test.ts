import { describe, it, expect, vi } from 'vitest'
import { ref, type Ref } from 'vue'
import { useLayoutBootstrap } from '@/composables/useLayoutBootstrap'
import type { SideView } from '@/composables/usePanelLayout'
import type { UIStateData } from '@/stores/uiState'

// bindPendingActionWatch 的分发契约单测（P-20261003-140 补）：
// bootstrap 本体依赖宿主状态无法在 jsdom 复刻，此处只装配 pendingAction
// watch 所需的最小 deps（其余方法不被该 watch 触达）。
// 已有覆盖面：terminal/panel/url/preview 分支由 notify-jump 等 e2e 真实例
// 端到端锁定；这里补 watch-fallback 分支（通知动作 → 翻转回调）与
// consumeAction 兜底（未知 action 也要消费防悬挂）。

function makeDeps() {
  return {
    getInstanceState: () => Promise.resolve(null),
    showRemoteConsole: ref(false),
    sidePanelWidth: ref(260),
    bottomPanelHeight: ref(300),
    showSidePanel: ref(true),
    showBottomPanel: ref(true),
    sideView: ref<'files'>('files'),
    bottomTab: ref('terminal'),
    commitLocation: ref(''),
    bottomPanelMaximized: ref(false),
    bottomPanelEditorMaximized: ref(false),
    splitOpen: ref(false),
    restoreSplitFiles: () => Promise.resolve(),
    restoreUntitledDrafts: () => Promise.resolve(),
    reconcileStaleDrafts: () => Promise.resolve(),
    ensureInstancesFresh: () => Promise.resolve(),
    selectInstance: () => Promise.resolve(),
    startInstanceId: () => 'local',
    currentProjectId: () => '',
    hasProject: () => false,
    setCurrentProject: () => {},
    consumePendingProjectId: () => null,
    consumeExplicitSelectId: () => null,
    fetchProjects: () => Promise.resolve(),
    fetchAllAheadBehind: () => Promise.resolve(),
    fetchBuildInfo: () => {},
    fetchStatus: () => {},
    // 布局恢复存在性核实（P-20261213-1）：缺省恒等返回（全量保留），主组/分屏
    // 剔除用例按需覆写
    filterExistingFiles: (paths: string[]) => Promise.resolve(paths),
    persistPrunedEditorLayout: () => Promise.resolve(),
    openFileByPath: () => Promise.resolve(),
    openFilesCount: () => 0,
    setActiveFileIndex: () => {},
    restoreGitPanel: () => {},
  }
}

function bindAction() {
  const pendingAction: Ref<{ projectId?: string; action?: string; actionPayload?: unknown; title?: string; body?: string } | null> = ref(null)
  const consumed = vi.fn()
  const handlers = {
    switchProject: vi.fn(),
    openTerminalTab: vi.fn(),
    togglePanel: vi.fn(),
    openUrl: vi.fn(),
    openPreviewPort: vi.fn(),
    watchFallbackToggle: vi.fn(),
    agentFix: vi.fn(),
    switchInstance: vi.fn(),
    monitorFleet: vi.fn(),
  }
  const { bindPendingActionWatch } = useLayoutBootstrap(makeDeps())
  bindPendingActionWatch(pendingAction, consumed, handlers)
  return { pendingAction, consumed, handlers }
}

describe('useLayoutBootstrap bindPendingActionWatch watch-fallback 分支', () => {
  it('watch-fallback 动作触发翻转回调并消费 pendingAction', async () => {
    const { pendingAction, consumed, handlers } = bindAction()
    pendingAction.value = { action: 'watch-fallback', actionPayload: 'toggle' }
    await Promise.resolve()
    await Promise.resolve()
    expect(handlers.watchFallbackToggle).toHaveBeenCalledTimes(1)
    expect(consumed).toHaveBeenCalledTimes(1)
    // 其他分发分支不误触
    expect(handlers.openTerminalTab).not.toHaveBeenCalled()
    expect(handlers.togglePanel).not.toHaveBeenCalled()
    expect(handlers.openPreviewPort).not.toHaveBeenCalled()
  })

  it('空 payload 的 watch-fallback 同样触发（翻转语义不依赖 payload）', async () => {
    const { pendingAction, handlers } = bindAction()
    pendingAction.value = { action: 'watch-fallback' }
    await Promise.resolve()
    await Promise.resolve()
    expect(handlers.watchFallbackToggle).toHaveBeenCalledTimes(1)
  })

  // agent-fix 分支（P-20261003-289）：payload=部署任务 id 整项转交修复链，
  // title/body 随行供补拉失效降级组 prompt
  it('agent-fix 动作整项转交修复链（payload+title+body）并消费 pendingAction', async () => {
    const { pendingAction, consumed, handlers } = bindAction()
    pendingAction.value = {
      action: 'agent-fix',
      actionPayload: 'sc_dt_1',
      title: '部署失败：e2e-host · simple_coding',
      body: 'ssh dial: refused',
    }
    await Promise.resolve()
    await Promise.resolve()
    expect(handlers.agentFix).toHaveBeenCalledTimes(1)
    expect(handlers.agentFix).toHaveBeenCalledWith(
      expect.objectContaining({ actionPayload: 'sc_dt_1', title: expect.stringContaining('部署失败'), body: 'ssh dial: refused' }),
    )
    expect(consumed).toHaveBeenCalledTimes(1)
    // 其他分发分支不误触
    expect(handlers.watchFallbackToggle).not.toHaveBeenCalled()
    expect(handlers.openTerminalTab).not.toHaveBeenCalled()
  })

  it('未知 action 不触发任何分支但仍消费（防 pendingAction 悬挂）', async () => {
    const { pendingAction, consumed, handlers } = bindAction()
    pendingAction.value = { action: 'no-such-type' }
    await Promise.resolve()
    await Promise.resolve()
    expect(handlers.watchFallbackToggle).not.toHaveBeenCalled()
    expect(handlers.agentFix).not.toHaveBeenCalled()
    expect(consumed).toHaveBeenCalledTimes(1)
  })

  // monitor-fleet 分支（P-20261005-145）：编队完成通知直达大屏聚合卡，
  // payload=编队 batchId 原样转交（路由跳转由 useLayoutShell 接线承担）
  it('monitor-fleet 动作转交编队 batchId 并消费 pendingAction', async () => {
    const { pendingAction, consumed, handlers } = bindAction()
    pendingAction.value = { action: 'monitor-fleet', actionPayload: 'fleet-1759987200000000000' }
    await Promise.resolve()
    await Promise.resolve()
    expect(handlers.monitorFleet).toHaveBeenCalledTimes(1)
    expect(handlers.monitorFleet).toHaveBeenCalledWith('fleet-1759987200000000000')
    expect(consumed).toHaveBeenCalledTimes(1)
    expect(handlers.openTerminalTab).not.toHaveBeenCalled()
  })

  // 跨项目跳转接切换守卫（P-20261003-105）：switchProject 返回裁决——
  // true（含守卫同步放行）分发后续动作；false（草稿确认选「取消」）整条放弃
  // 但仍消费（用户已裁决留在原项目，重试只会再弹一次）
  it('switchProject 放行（true）→ 分发后续动作', async () => {
    const { pendingAction, consumed, handlers } = bindAction()
    handlers.switchProject.mockResolvedValue(true)
    pendingAction.value = { projectId: 'p2', action: 'panel', actionPayload: 'changes' }
    await vi.waitFor(() => expect(handlers.togglePanel).toHaveBeenCalledTimes(1))
    expect(handlers.switchProject).toHaveBeenCalledWith('p2')
    expect(handlers.togglePanel).toHaveBeenCalledWith('changes')
    expect(consumed).toHaveBeenCalledTimes(1)
  })

  it('switchProject 取消（false）→ 放弃后续动作但仍消费', async () => {
    const { pendingAction, consumed, handlers } = bindAction()
    handlers.switchProject.mockResolvedValue(false)
    pendingAction.value = { projectId: 'p2', action: 'terminal', actionPayload: 's1' }
    await vi.waitFor(() => expect(consumed).toHaveBeenCalledTimes(1))
    expect(handlers.openTerminalTab).not.toHaveBeenCalled()
  })

  // immediate 回放（P-20261007-15）：路由桥接链（通知 store 非 project 路由先
  // push /project）落进项目页时 pendingAction 已是存量，绑定时刻立即分发——
  // 此前 watch 非 immediate，桥接带来的存量无人回放、动作彻底丢失
  it('绑定时刻的存量 pendingAction 立即回放（immediate）', async () => {
    const pendingAction: Ref<{ projectId?: string; action?: string; actionPayload?: unknown; title?: string; body?: string } | null> =
      ref({ action: 'watch-fallback', actionPayload: 'toggle' })
    const consumed = vi.fn()
    const handlers = {
      switchProject: vi.fn(),
      openTerminalTab: vi.fn(),
      togglePanel: vi.fn(),
      openUrl: vi.fn(),
      openPreviewPort: vi.fn(),
      watchFallbackToggle: vi.fn(),
      agentFix: vi.fn(),
      switchInstance: vi.fn(),
      monitorFleet: vi.fn(),
    }
    const { bindPendingActionWatch } = useLayoutBootstrap(makeDeps())
    bindPendingActionWatch(pendingAction, consumed, handlers)
    await vi.waitFor(() => expect(handlers.watchFallbackToggle).toHaveBeenCalledTimes(1))
    expect(consumed).toHaveBeenCalledTimes(1)
  })

  // 绑定时无存量：immediate 对 null 无操作（挂载期零副作用——正常页内路径不变）
  it('绑定时刻 pendingAction 为 null 零副作用', async () => {
    const { pendingAction, consumed, handlers } = bindAction()
    // bindAction 内部绑定后同步断言：immediate 首帧（null）未触发任何分发
    expect(handlers.watchFallbackToggle).not.toHaveBeenCalled()
    expect(consumed).not.toHaveBeenCalled()
    // 后续正常 set 仍照常分发（回放不吞后续变更）
    pendingAction.value = { action: 'monitor-fleet', actionPayload: 'b1' }
    await vi.waitFor(() => expect(handlers.monitorFleet).toHaveBeenCalledTimes(1))
    expect(consumed).toHaveBeenCalledTimes(1)
  })
})

// 项目仪表盘默认落点（P-20261005-224）：bootstrap 对「显式进入项目」且偏好开启
// 时申请落位；刷新恢复（无显式标记）/偏好关闭不落。让位条件在宿主闭包内裁决，
// 本单测只锁 bootstrap 侧的触发纪律
describe('useLayoutBootstrap 项目仪表盘默认落点', () => {
  function landingDeps(opts: { explicit: boolean; landing: boolean }) {
    const openDashboardLanding = vi.fn()
    const deps = {
      ...makeDeps(),
      hasProject: () => true,
      consumeExplicitSelectId: () => (opts.explicit ? 'p1' : null),
      getDashboardLanding: () => Promise.resolve(opts.landing),
      openDashboardLanding,
    }
    return { openDashboardLanding, deps }
  }

  it('显式进入 + 偏好开启 → 申请落位', async () => {
    const { openDashboardLanding, deps } = landingDeps({ explicit: true, landing: true })
    await useLayoutBootstrap(deps).bootstrap()
    expect(openDashboardLanding).toHaveBeenCalledTimes(1)
  })

  it('刷新恢复（无显式标记）→ 不落', async () => {
    const { openDashboardLanding, deps } = landingDeps({ explicit: false, landing: true })
    await useLayoutBootstrap(deps).bootstrap()
    expect(openDashboardLanding).not.toHaveBeenCalled()
  })

  it('显式进入 + 偏好关闭 → 不落', async () => {
    const { openDashboardLanding, deps } = landingDeps({ explicit: true, landing: false })
    await useLayoutBootstrap(deps).bootstrap()
    expect(openDashboardLanding).not.toHaveBeenCalled()
  })
})

// 侧栏视图归一（P-20261108-2）：'notes' 随笔记迁出侧栏退役——旧存档残值经
// restoreLayoutOnly 回落 files（bottomTab 'commit'→'git' 同款），不让 SidePanel
// 分发链落末位 v-else 渲染提交面板（与活动栏高亮错位的死分支）
describe('useLayoutBootstrap 布局恢复 sideView 归一', () => {
  function restoreDeps(savedSideView: string) {
    const sideView = ref<SideView>('todos')
    const deps = {
      ...makeDeps(),
      sideView,
      getInstanceState: () => Promise.resolve({ layout: { sideView: savedSideView, showSidePanel: true } } as unknown as UIStateData),
    }
    return { sideView, deps }
  }

  it("旧存档 sideView='notes'（已退役）恢复为 files", async () => {
    const { sideView, deps } = restoreDeps('notes')
    await useLayoutBootstrap(deps).bootstrap()
    expect(sideView.value).toBe('files')
    expect(deps.showSidePanel.value).toBe(true)
  })

  it('未知值同样回落 files；合法值原样恢复', async () => {
    const bad = restoreDeps('no-such-view')
    await useLayoutBootstrap(bad.deps).bootstrap()
    expect(bad.sideView.value).toBe('files')
    const ok = restoreDeps('stream')
    await useLayoutBootstrap(ok.deps).bootstrap()
    expect(ok.sideView.value).toBe('stream')
  })
})

// 树展开/终端 tab 恢复退役（P-20261114-2 审计定案）：两车道真源在 localStorage
// 各自键控面（sc.fileTree.expanded.<pid> / sc.term.activeTabMap），FileTreeView/
// TerminalView 挂载自恢复时序总在其后——uiState 侧恢复段收到的恒是 collect
// 已退役的空值或历史遗留真值。此处钉住：legacy 记录即便携带真值，bootstrap
// 也零异常且不触碰编辑器打开链（无恢复桥可触）——防「死恢复口」回潮
describe('useLayoutBootstrap 已退役恢复段（树展开/终端 tab）', () => {
  it('legacy 记录携带 fileTree.expandedDirs/terminal.activeTabId 真值时零异常跳过', async () => {
    const deps = {
      ...makeDeps(),
      getInstanceState: () => Promise.resolve({
        projectId: 'p1',
        editor: { openFiles: ['a.ts'], activeIndex: 0 },
        fileTree: { expandedDirs: ['src/', 'docs/'], selectedFile: 'src/a.ts' },
        terminal: { activeTabId: 'sess-legacy' },
      } as unknown as UIStateData),
      hasProject: () => true,
      currentProjectId: () => 'p1',
      openFileByPath: vi.fn(),
    }
    await expect(useLayoutBootstrap(deps).bootstrap()).resolves.toBe(true)
    // 主组文件恢复照常工作（未退役车道不受影响）
    expect(deps.openFileByPath).toHaveBeenCalledWith('a.ts')
  })
})

// 布局恢复存在性核实（P-20261213-1 定向修复）：持久化清单残留已删文件时，
// 恢复链逐路径盲开会各打 file-policy + file 两个 404（instance-switch-regression
// 零 API 错误不变式红）。回归锚钉三件事：缺失条目不再进入打开链（打开链是
// filePolicy+file 404 的唯一来源——不到达 openFileByPath 即网络面零请求，
// 网络级断言由该 e2e 的 response 监听全量兜底）、剔除后的清单落盘、其余条目
// 照常打开。约束①在补丁形状上钉死：只发确有剔除的子键 + 活跃位必要平移
describe('useLayoutBootstrap 布局恢复存在性核实（P-20261213-1）', () => {
  function pruneDeps(opts: {
    openFiles: string[]
    activeIndex?: number
    splitFiles?: string[]
    splitActiveFile?: string
    splitOpen?: boolean
    alive: string[] // filterExistingFiles 返回的存活子集（宿主已按布尔筛过）
  }) {
    const persisted: Array<Record<string, unknown>> = []
    const deps = {
      ...makeDeps(),
      getInstanceState: () => Promise.resolve({
        projectId: 'p1',
        editor: {
          openFiles: opts.openFiles,
          activeIndex: opts.activeIndex ?? -1,
          ...(opts.splitFiles ? { splitOpen: opts.splitOpen ?? true, splitFiles: opts.splitFiles, splitActiveFile: opts.splitActiveFile ?? '' } : {}),
        },
      } as unknown as UIStateData),
      hasProject: () => true,
      currentProjectId: () => 'p1',
      openFileByPath: vi.fn(() => Promise.resolve()),
      // 打开链桩不真插签：存活计数按「存活清单 ∩ 主组清单」模拟占位入列后的
      // openFilesCount（bootstrap 的活跃位越界守卫依赖它）
      openFilesCount: () => opts.alive.filter(p => opts.openFiles.includes(p)).length,
      setActiveFileIndex: vi.fn(),
      filterExistingFiles: vi.fn((paths: string[]) => {
        const aliveSet = new Set(opts.alive)
        return Promise.resolve(paths.filter(p => aliveSet.has(p)))
      }),
      persistPrunedEditorLayout: vi.fn((patch: Record<string, unknown>) => {
        persisted.push(patch)
        return Promise.resolve()
      }),
      restoreSplitFiles: vi.fn(() => Promise.resolve()),
    }
    return { deps, persisted }
  }

  it('回归锚：清单含缺失路径 → 零打开请求、该条目剔除落盘、其余条目照常打开', async () => {
    const { deps, persisted } = pruneDeps({
      openFiles: ['alive-a.ts', 'dead-b.ts', 'alive-c.ts'],
      activeIndex: 1, // 活跃位恰指向缺失条目
      alive: ['alive-a.ts', 'alive-c.ts'],
    })
    await useLayoutBootstrap(deps).bootstrap()
    // 缺失条目不进入打开链（file-policy/file 404 的来源即此链）
    expect(deps.openFileByPath).toHaveBeenCalledTimes(2)
    expect(deps.openFileByPath).toHaveBeenCalledWith('alive-a.ts')
    expect(deps.openFileByPath).toHaveBeenCalledWith('alive-c.ts')
    expect(deps.openFileByPath).not.toHaveBeenCalledWith('dead-b.ts')
    // 剔除后的清单落盘：只含剔除差异 + 活跃位必要平移（原活跃 dead-b → 同位
    // 钳到存活清单末位 alive-c）
    expect(deps.persistPrunedEditorLayout).toHaveBeenCalledTimes(1)
    expect(persisted[0]).toEqual({ openFiles: ['alive-a.ts', 'alive-c.ts'], activeIndex: 1 })
    expect(deps.setActiveFileIndex).toHaveBeenCalledWith(1)
  })

  it('活跃位之前有剔除 → 索引按剔除数平移（活跃签自身存活）', async () => {
    const { deps, persisted } = pruneDeps({
      openFiles: ['dead-0.ts', 'alive-a.ts', 'alive-b.ts'],
      activeIndex: 2, // alive-b
      alive: ['alive-a.ts', 'alive-b.ts'],
    })
    await useLayoutBootstrap(deps).bootstrap()
    expect(persisted[0]).toEqual({ openFiles: ['alive-a.ts', 'alive-b.ts'], activeIndex: 1 })
    expect(deps.setActiveFileIndex).toHaveBeenCalledWith(1)
    expect(deps.openFileByPath).not.toHaveBeenCalledWith('dead-0.ts')
  })

  it('全部条目缺失 → 清空后的清单照实落盘（activeIndex 收敛 -1）、零打开', async () => {
    const { deps, persisted } = pruneDeps({
      openFiles: ['dead.ts'],
      activeIndex: 0,
      alive: [],
    })
    await useLayoutBootstrap(deps).bootstrap()
    expect(deps.openFileByPath).not.toHaveBeenCalled()
    expect(persisted[0]).toEqual({ openFiles: [], activeIndex: -1 })
    expect(deps.setActiveFileIndex).not.toHaveBeenCalled()
  })

  it('核实全存活 / 核实不可用（宿主恒等返回）→ 零落盘、全量照常打开', async () => {
    const all = pruneDeps({ openFiles: ['a.ts', 'b.ts'], activeIndex: 0, alive: ['a.ts', 'b.ts'] })
    await useLayoutBootstrap(all.deps).bootstrap()
    expect(all.deps.persistPrunedEditorLayout).not.toHaveBeenCalled()
    expect(all.deps.openFileByPath).toHaveBeenCalledTimes(2)
    // 核实端点失败时宿主契约是原样返回全量（保守保留）——行为与全存活一致
    const kept = pruneDeps({ openFiles: ['a.ts', 'gone.ts'], activeIndex: 0, alive: ['a.ts', 'gone.ts'] })
    await useLayoutBootstrap(kept.deps).bootstrap()
    expect(kept.deps.persistPrunedEditorLayout).not.toHaveBeenCalled()
    expect(kept.deps.openFileByPath).toHaveBeenCalledWith('gone.ts')
  })

  it('空清单零核实请求（filterExistingFiles 不被调用）', async () => {
    const { deps } = pruneDeps({ openFiles: [], alive: [] })
    await useLayoutBootstrap(deps).bootstrap()
    expect(deps.filterExistingFiles).not.toHaveBeenCalled()
    expect(deps.persistPrunedEditorLayout).not.toHaveBeenCalled()
  })

  it('分屏组清单剔除：死项出落盘补丁、活跃分屏签失效收敛空串、存活项照常恢复', async () => {
    const { deps, persisted } = pruneDeps({
      openFiles: ['main.ts'],
      activeIndex: 0,
      splitFiles: ['dead-s.ts', 'alive-s.ts'],
      splitActiveFile: 'dead-s.ts',
      alive: ['main.ts', 'alive-s.ts'],
    })
    await useLayoutBootstrap(deps).bootstrap()
    // 主组无剔除 → 补丁不带 openFiles/activeIndex（只动剔除面）
    expect(persisted[0]).toEqual({ splitFiles: ['alive-s.ts'], splitActiveFile: '' })
    // 分屏恢复只开存活项（restoreSplitFromPaths 内的打开失败降级留给核实后的窗口期）
    expect(deps.restoreSplitFiles).toHaveBeenCalledWith(['alive-s.ts'], 'dead-s.ts')
  })
})
