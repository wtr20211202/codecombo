import { defineStore } from 'pinia'
import { ref } from 'vue'
import { uiStateApi, type TaskItem } from '../api/client'
import { useInstanceStore } from './instance'
import type { AgentTaskTemplate } from '../utils/agentTaskTemplate'
import type { DiffComment } from '../utils/diffComments'
import { normalizeDiffComments } from '../utils/diffComments'
import type { BookmarkRecord } from '../utils/bookmarkAnchor'
import { normalizeBookmarkRecords } from '../utils/bookmarkAnchor'

/** 任务运行器运行历史条目（P-20261002-120）：一次运行 = 一条。
 *  task 存触发时刻的任务定义快照（原任务定义），重跑按快照重触发 */
export interface TaskRunEntry {
  task: TaskItem
  /** 触发时间戳（ms）——区分同任务的多次运行 */
  at: number
}

/** Markdown 编辑器三态显示模式（P-20261003-18）：source 源码 / preview 预览 / split 分屏 */
export type EditorMdMode = 'source' | 'preview' | 'split'

/** UI 状态持久化数据面（/api/ui-state 实例记录）。
 *  纪律（P-20261006-24）：新增「固定形状嵌套命名空间」顶层键必须同步登记
 *  NESTED_UISTATE_SUBFIELDS 注册表（键级补丁协议是命名空间级浅合并，不登记
 *  则「携带父键缺子键」的补丁会把基底子键剥掉——钉选丢失根因模式）；整表
 *  Record 命名空间须记入注册表范围类型的排除清单（缺子键 = 有意删除）。
 *  漏登由注册表 satisfies 对账断言编译期兜底 */
export interface UIStateData {
  instanceId?: string
  projectId?: string
  editor?: {
    openFiles: string[]
    activeIndex: number
    // scrollPositions（Monaco 滚动位置记忆）已显式退役删除（P-20261114-2-S2
    // 裁决，终结论见 docs/ui-state-audit-20261114.md 二节/七节 #2）：S1 审计
    // 实证从未有任何写端/恢复端（collect 恒写 {}），实现属新收集/恢复链不属
    // 点修，故不走「字段保留兼容」而整体删除——类型面、NESTED_UISTATE_SUBFIELDS
    // 登记行、collect 写面四处同步清退。旧记录残留的 scrollPositions 键成为
    // 沉淀数据无人读写（服务端按命名空间浅合并，editor 下次补丁自然冲掉），
    // 向后兼容零迁移
    /** 分屏开合（P-13）；分屏组文件清单/活跃位见下两字段（P-20261002-94 起一并记忆） */
    splitOpen?: boolean
    /** 分屏组（组 1）路径清单（P-20261002-94）：与主组 openFiles 同为项目相对
     *  路径，恢复时已删文件降级跳过；采集端剔除 untitled/diff/预览签并截到
     *  上限（SPLIT_FILES_MAX，useLayoutState 收口） */
    splitFiles?: string[]
    /** 分屏组活跃路径（P-20261002-94）：'' = 无活跃或活跃签不可恢复（被剔除/
     *  截掉） */
    splitActiveFile?: string
    /** 分屏方向（P-20261005-230 正交拆分）：horizontal=左右（缺省）/ vertical=上下。
     *  可选字段向后兼容——旧记录无此键（=横向行为完全不变，幂等读取），脏值读取端
     *  回落横向 */
    splitDirection?: 'horizontal' | 'vertical'
  }
  fileTree?: {
    /** 恒空字段（P-20261114-2 审计定案）：树展开真源 = FileTreeView 的
     *  localStorage 按项目键 `sc.fileTree.expanded.<projectId>`（watch 回写/
     *  挂载自恢复/useLayoutReset 清键对账），uiState 侧自 init commit 起恒写
     *  空表（collect 面已退役此键）；bootstrap 亦不再消费本字段。字段保留为
     *  旧记录读取兼容 */
    expandedDirs: string[]
    /** 恒空字段（同上定案）：无写端无恢复端，选中文件跟随时事实派生 */
    selectedFile: string
    /** 常用目录钉选（P-20261002-97）：projectId -> 有序路径表（新→旧，上限 8）。
     *  做成映射而非平铺数组：实例内切换项目时 fileTree 命名空间会被新项目快照
     *  整体覆盖（agentTerminal.projectSessionOrder 同款项目级键控先例），平铺
     *  列表只留得住「保存时刻的当前项目」达不成项目级持久 */
    pinnedDirs?: Record<string, string[]>
  }
  layout?: {
    sidePanelWidth: number
    bottomPanelHeight: number
    showSidePanel: boolean
    showBottomPanel: boolean
    sideView: string
    bottomTab: string
    commitLocation?: 'sidebar' | 'bottom'
    bottomPanelMaximized?: boolean
    bottomPanelEditorMaximized?: boolean
  }
  terminal?: {
    /** 恒空字段（P-20261114-2 审计定案）：终端激活 tab 真源 =
     *  localStorage `sc.term.activeTabMap`（terminalActiveTab recall/remember，
     *  TerminalView 项目切换恢复），uiState 侧自 init commit 起恒写空串
     *  （collect 面已退役此键）；bootstrap 亦不再消费本字段。字段保留为旧
     *  记录读取兼容 */
    activeTabId: string
  }
  gitPanel?: {
    /** 漏收集定案（P-20261114-2 审计）：collapsedSections 真值从未进 collect 面
     *  （extra 自 init commit 未接线）→ 恒空；恢复桥 restoreGitPanel 在位等重接
     *  （升格项，见 docs/ui-state-audit-20261114.md）。selectedBranch 恒空是有意
     *  ——分支跟随 git 事实派生，不持久化选择 */
    collapsedSections: string[]
    selectedBranch: string
  }
  // 远程控制台（项目页内嵌视图）——tab 列表 + 主机目录分组 + 视图可见性，
  // 低频写入即时保存，刷新后按此恢复（含自动回到远程视图）
  remoteConsole?: {
    tabs: { hostId: string; sessionId: string; title: string; tmuxName?: string }[]
    groups?: { id: string; name: string; hostIds: string[] }[]
    /** 根级主机展示序（hostId 有序表，P-20261216-1；语义照 agentTerminal.projectOrder：
     *  未收录的主机按 store 自然序排尾，主机删除/移组由读端 filter/normalize 兜底，
     *  旧数据零迁移——缺键行为=现状自然序） */
    rootOrder?: string[]
    open?: boolean
    sidebarCollapsed?: boolean
  }
  // 智能体（系统级多会话终端）——会话分组 + 侧栏折叠 + 项目分组折叠/排序
  agentTerminal?: {
    groups?: { id: string; name: string; sessionIds: string[] }[]
    sidebarCollapsed?: boolean
    /** 项目分组折叠集合（projectId 列表） */
    collapsedProjects?: string[]
    /** 自定义分组折叠集合（P-20261111-1-S1，groupId 列表；缺键 = 全展开，旧数据零迁移） */
    collapsedGroups?: string[]
    /** 项目分组展示序（projectId 有序表，未收录的项目按自然序排在尾部） */
    projectOrder?: string[]
    /** 项目内会话手动序（projectId -> sessionIds 有序表；default 排序模式生效） */
    projectSessionOrder?: Record<string, string[]>
    /** 最后查看的会话 id（boot 恢复选中用；跨刷新延续查看上下文） */
    lastViewedSessionId?: string
  }
  // dsh 控制台主区视图/首页浮层可见性——刷新后原样恢复。开态按场景分槽
  // （P-20261114-4-S2 工作面场景归属隔离持久化面）：open = project 槽（旧单槽值
  // 原位即 project 槽，向后兼容零迁移；旧前端读新档忽略未知子字段零影响），
  // homeOpen = home 槽（首页浮层独立槽位，旧存档无键 = home 场景按关恢复）
  dshConsole?: {
    open?: boolean
    /** home 场景槽（P-20261114-4-S2）：首页浮层开态独立于项目页主区 */
    homeOpen?: boolean
  }
  // 文件分享管理主区视图可见性（P-20261112-6-S3，dshConsole 同族口径）——
  // 远程/dsh/笔记开态均持久化唯它不落的族内缺口补齐：刷新后分享管理控制台
  // 原样恢复（项目页主区视图，无首页形态）。旧存档无键 = 不恢复（零迁移）
  shareManager?: {
    open?: boolean
  }
  // 笔记独立视图/首页 overlay 可见性（P-20261112-6-S1，dshConsole 同族口径）——
  // 刷新后原样恢复写作现场。开态按场景分槽（P-20261114-4-S2 工作面场景归属隔离
  // 持久化面）：open = project 槽（旧单槽值原位即 project 槽，向后兼容零迁移；
  // 旧前端读新档忽略未知子字段零影响），homeOpen = home 槽（旧存档无键 = home
  // 场景按关恢复）；activeId/sidebarOpen/mode 是面板内容/呈现态不随场景分槽
  // （笔记单库跨宿主同数据，P-20261108-3）。
  // activeId（P-20261112-6-S2）：写作现场的活动篇——select()/createNote() 成功
  // 即写、占位篇不记（无服务端实体）；loadList 保底选篇两段式数据源（持久化 id
  // 仍在清单 → 选中它，否则回落 updatedAt 首篇）。旧存档无键/脏值 = '' → 天然
  // 落第二段，向后兼容零迁移
  // sidebarOpen/mode（P-20261112-6-S3）：面板呈现态（管理侧栏开合 + edit|preview
  // 模式）——NotesPanel 每宿主挂载各自实例化，落盘让呈现态跨刷新与跨路由宿主
  // 切换一致；sidebarOpen 恢复仅桌宽生效（窄屏默认收起是出厂口径，消费端守卫），
  // mode 无宽条件。旧存档无键/脏值 = null/'' → 出厂回落，零迁移
  notesView?: {
    open?: boolean
    /** home 场景槽（P-20261114-4-S2）：首页 overlay 开态独立于项目页主区 */
    homeOpen?: boolean
    activeId?: string
    sidebarOpen?: boolean
    mode?: string
  }
  // 项目仪表盘（P-20261005-224）：landing = 进入项目时的默认落点偏好（开 =
  // 从首页等显式入口进项目先落仪表盘视图）；视图本身的显隐不落盘（纯查看面，
  // 刷新回上次工作形态）。独立命名空间同 layoutLock 理由——collect 不认识本键
  // 会被浅合并抹掉；layout 重置不波及
  dashboard?: {
    landing?: boolean
  }
  // 任务面板运行历史（P-20261002-120）：按次记录的运行条目（新→旧，至多
  // 5 条）——每次运行（含重跑）产生新条目，不复用旧记录、at 时间戳区分同
  // 任务多次运行；task 为触发时的任务定义快照，重跑以快照重触发，不依赖
  // 清单仍含该任务（旧版 recent 为 `source::cwd::name` 键、无法还原命令，
  // 读取时静默丢弃，由后续运行自然重建）
  taskRunner?: {
    recent?: TaskRunEntry[]
  }
  // 工作现场存档点（P-20261002-84）：projectId → 命名快照列表（新→旧）。
  // 快照是 uiState 的项目级副本（主组标签清单/活跃文件/面板开合与宽度/树展开/
  // 分支名），collectCurrentUIState 不认识本命名空间——auto-save 浅合并天然保留
  snapshots?: Record<string, WorkspaceSnapshot[]>
  // 编辑器书签锚（P-20261002-131）：projectId → 文件相对路径 → 书签记录表（行升序；
  // 记录 = 行号 + 行内容锚，P-20261004-105 扩展——旧纯行号数组 number[] 读取端
  // 原样收编为无锚记录降级，向后兼容不要求清数据）。
  // 项目维度持久化（跨刷新/跨文件往返一键跳回），条目上限在写入方
  // useEditorBookmarks 内收口（每项目 ≤ 100 行，防 uiState 膨胀）；
  // collectCurrentUIState 不认识本命名空间——auto-save 浅合并天然保留（同 snapshots）
  bookmarks?: Record<string, Record<string, BookmarkRecord[]>>
  // diff 审阅留言（P-20261003-279）：projectId → 文件相对路径 → 行级留言列表。
  // 产出 diff 审阅的「这里要改」沉淀（多轮审阅记录，重开 diff 还在），锚点 =
  // 右侧工作区版本行号 + 留言时行内容快照（漂移容忍在写入方 useDiffComments
  // 收口：每项目 ≤ 100 条、读取端形状防御）；collect 不认识本键——auto-save
  // 浅合并天然保留（同 bookmarks）
  diffComments?: Record<string, Record<string, DiffComment[]>>
  // Markdown 模式偏好（P-20261003-18）：上次使用的 md 三态（EditorMdMode）。
  // 打开 .md 恢复；独立命名空间而非塞进 editor——collectCurrentUIState 每次自动
  // 保存整体重建 editor 键（浅合并按命名空间替换），未知字段会被静默抹掉
  //（fileTree.pinnedDirs 同款教训）；collect 不认识本键——auto-save 浅合并天然保留
  editorPrefs?: {
    mdMode?: string
  }
  // 智能体任务模板（P-20261002-16）：用户定制后的有序模板表。items 缺省 =
  // 未定制（消费端展示 i18n 实时派生的出厂预置，见 useAgentTaskTemplates）；
  // collect 不认识本键——auto-save 浅合并天然保留（同 snapshots/bookmarks）
  agentTaskTemplates?: {
    items?: AgentTaskTemplate[]
  }
  // 布局锁定（P-20261003-180）：防误拖 toggle 状态。独立命名空间而非塞进
  // layout——collectCurrentUIState 整体重建 layout 键（浅合并按命名空间替换），
  // 未收录字段会被静默抹掉（editorPrefs.mdMode 同款教训）；layout 重置
  // （resetLayoutState 只动 layout/fileTree）亦不波及本开关
  layoutLock?: {
    locked?: boolean
  }
  // 活动栏面板手动序（P-20261003-252）：rail-top 面板 id 有序表（拖拽重排产物，
  // 消费端 panels/registry.ts 的 panelList）。独立命名空间而非塞进 layout——
  // collect 不认识本键会被浅合并抹掉（layoutLock 同款教训）；顺序是用户策展的
  // 个性化偏好（同 agentTerminal.projectOrder / fileTree.pinnedDirs 哲学），
  // layout 重置不波及。恢复走 bootstrap 已拉取快照（restoreRailTopOrder），
  // 无独立读取器
  railOrder?: {
    railTop?: string[]
  }
  // 值班大屏卡片类目布局（P-20261004-18）：活动卡类目顺序 + 隐藏集。独立命名
  // 空间同 railOrder 理由——collect 不认识本键（monitor 页也无 collect 写端，
  // 编辑动作走 saveMonitorBoardLayout 即时键级补丁），浅合并天然保留；类目
  // 顺序/显隐是用户策展的值守偏好而非布局几何，layout 重置不波及。形状防御
  // 分两层：本读取器只做数组/字符串清洗，已知类目 id 收敛在
  // utils/monitorBoardLayout（面板注册表 restoreRailTopOrder 同款分工）
  monitorBoard?: {
    cardOrder?: string[]
    hiddenCards?: string[]
  }
  // 通知中心未读分界线（P-20261003-259）：lastSeenAt = 上次查看时点（面板关闭
  // 时刻 ms）。通知列表按条目 time 与之比较渲染「上次查看后 N 条新增」分界线；
  // 面板关闭即写、打开读（跨刷新/跨标签延续）。独立命名空间同 layoutLock 理由
  // ——collectCurrentUIState 不认识本键，键级补丁浅合并天然保留
  notificationCenter?: {
    lastSeenAt?: number
  }
  // 同步中心配置记忆（P-20261023-1 方案③「配置记忆 + 重跑上次」）：上次手动
  // 同步的方向/对端集/项目集/上下文集。执行成功即写、面板打开读（首屏一键
  // 重跑）。独立命名空间同 layoutLock 理由——collect 不认识本键，键级补丁
  // 浅合并天然保留
  sync?: {
    direction?: 'pull' | 'push'
    peers?: string[]
    projects?: string[]
    contexts?: string[]
  }
  // 冲突 agent 派单模板记忆（P-20261008-10）：template = 用户上次发起委派时的
  // 偏离默认措辞（trim 后）。独立命名空间同 layoutLock 理由——collect 不认识
  // 本键，键级补丁浅合并天然保留；全局口径（偏好措辞与项目弱相关）。'' 缺省
  // = 无记忆（弹层回 i18n 实时派生默认，防默认文案播种凝固，useAgentTaskTemplates
  // 同哲学）；读取端形状防御在 getConflictAgentTemplate
  conflictAgent?: {
    template?: string
  }
}

// ============== 嵌套命名空间子字段注册表（P-20261006-24） ==============
//
// 「UI 状态保持语义登记」与本表的关系（P-20261114-2-S2 定案）：语义级登记
// （每项{车道，恢复时机，清除语义}，与 docs/PERSISTENCE_LANES.md「UI 状态
// 保持矩阵」逐行对应）**不扩族进本表、另立新表**
// web/src/persistence/uiStateLanes.json。理由：①本表值形态 Record<sf, true>
// 是 backfillNestedSubfields 的键名面（Object.keys(subfields) 逐子字段回填），
// 扩语义字段会破坏 SubfieldTable 类型（Record<keyof …, true> 全键必需）与
// 回填语义（语义字段会被误当子字段名遍历）；②本表只覆盖 uiState 命名空间
// 的子字段回填面，而登记纪律需覆盖三轨全域（collect 面/专用读写器/localStorage
// 键控面/临时态），两表口径不同；③新表为纯数据（供 check:uistate-lanes 门禁
// 与一致性单测读取），不参与运行时回填。两表分工：本表=键级补丁协议的回填
// 键名面（漏登由 satisfies 编译期兜底），新表=语义登记+存量豁免基线（漏登由
// check:uistate-lanes 门禁兜底）。

/** 注册表范围类型：UIStateData 的「固定形状嵌套命名空间」顶层键。排除三类：
 *  instanceId/projectId 标量；snapshots/bookmarks/diffComments 整表 Record
 *  命名空间——写端恒发完整表，「缺子键 = 有意删除」是语义而非事故，回填反而
 *  复活已删条目。新增键若属整表类，加入本排除清单即是显式归类动作 */
type NestedNamespaceKey = Exclude<
  keyof UIStateData,
  'instanceId' | 'projectId' | 'snapshots' | 'bookmarks' | 'diffComments'
>
/** 子字段清单形态：键必须穷尽该命名空间类型的全部子字段（Record 全键必需）——
 *  已知键新增子字段未补表 → satisfies 编译红 */
type SubfieldTable<K extends NestedNamespaceKey> = Record<keyof NonNullable<UIStateData[K]> & string, true>

/** 嵌套子字段注册表（P-20261006-24）：键级补丁协议是顶层命名空间浅合并（服务端
 *  整键替换），补丁「携带父键缺子键」会把基底里的子键剥掉——钉选重启丢失 bug
 * （e2e file-tree-pinned 实证，756e3753 根修）即 fileTree.pinnedDirs 单键踩中
 *  此模式。凡此表内命名空间：发送前定稿（finalizeRecord）与内存基底推进
 * （mergeKnownAll / patchNamespaces）统一经 backfillNestedSubfields 从基底回填
 *  缺失子字段。纪律：UIStateData 新增嵌套键必须入表、已知键新增子字段必须补
 *  表——漏登由 satisfies 对账断言编译期兜底（npm run check 红），表驱动单测
 *  uiState-nested-keys.test.ts 随新键自动覆盖（守卫模板） */
export const NESTED_UISTATE_SUBFIELDS = {
  editor: { openFiles: true, activeIndex: true, splitOpen: true, splitFiles: true, splitActiveFile: true, splitDirection: true },
  fileTree: { expandedDirs: true, selectedFile: true, pinnedDirs: true },
  layout: { sidePanelWidth: true, bottomPanelHeight: true, showSidePanel: true, showBottomPanel: true, sideView: true, bottomTab: true, commitLocation: true, bottomPanelMaximized: true, bottomPanelEditorMaximized: true },
  terminal: { activeTabId: true },
  gitPanel: { collapsedSections: true, selectedBranch: true },
  remoteConsole: { tabs: true, groups: true, rootOrder: true, open: true, sidebarCollapsed: true },
  agentTerminal: { groups: true, sidebarCollapsed: true, collapsedProjects: true, collapsedGroups: true, projectOrder: true, projectSessionOrder: true, lastViewedSessionId: true },
  dshConsole: { open: true, homeOpen: true },
  shareManager: { open: true },
  notesView: { open: true, homeOpen: true, activeId: true, sidebarOpen: true, mode: true },
  dashboard: { landing: true },
  taskRunner: { recent: true },
  editorPrefs: { mdMode: true },
  agentTaskTemplates: { items: true },
  layoutLock: { locked: true },
  railOrder: { railTop: true },
  monitorBoard: { cardOrder: true, hiddenCards: true },
  notificationCenter: { lastSeenAt: true },
  sync: { direction: true, peers: true, projects: true, contexts: true },
  conflictAgent: { template: true },
} as const satisfies { [K in NestedNamespaceKey]: SubfieldTable<K> }

/** 快照 schema 版本（P-20261003-68）：快照字段面广、随 uiState 演进需可辨识——
 *  恢复端只按已知字段防御式应用（未知字段忽略不崩），缺 version 的条目视为
 *  P-20261002-84 legacy（已知字段照常应用），不做硬门槛 */
export const WORKSPACE_SNAPSHOT_VERSION = 1

/** agent 会话组结构描述（P-20261003-68）：仅展示层分组结构（id/名称/成员有序表），
 *  恢复只写 uiState.agentTerminal.groups，不自动拉起会话（生命周期另管） */
export interface SnapshotAgentGroup {
  id: string
  name: string
  sessionIds: string[]
}

/** 工作现场存档（P-20261002-84）：「大改前存个档」的命名快照。
 *  分屏组文件列表不存——快照是策展预设位（存档时刻的精选现场），与 uiState
 *  自动持久化的分屏组清单（P-20261002-94 editor.splitFiles）语义分工，本条只含主组清单 */
export interface WorkspaceSnapshot {
  id: string
  /** schema 版本（P-20261003-68 起写入；缺省 = legacy，按已知字段应用） */
  version?: number
  name: string
  savedAt: number
  /** 存档时刻的当前分支（恢复时不同仅提示不强切） */
  branch: string
  editor: {
    /** 主组标签路径清单（项目相对路径） */
    openFiles: string[]
    /** 活跃标签路径（无活跃/活跃为 diff·草稿 = ''） */
    activeFile: string
    /** 分屏开合（P-20261003-68）：与 uiState.editor.splitOpen 同维度，只记开合
     *  不记分屏组文件列表（清单归 uiState 自动持久化 P-20261002-94，快照保持
     *  策展预设边界）；缺省 = 该维度不参与恢复 */
    splitOpen?: boolean
  }
  layout: {
    sidePanelWidth: number
    bottomPanelHeight: number
    showSidePanel: boolean
    showBottomPanel: boolean
    sideView: string
    bottomTab: string
  }
  /** 文件树展开目录（来源 localStorage 展开键——uiState 的 fileTree.expandedDirs
   *  被 auto-save 恒写空表，不可采） */
  fileTree?: {
    expandedDirs: string[]
  }
  /** agent 会话组结构（P-20261003-68）；缺省 = 该维度不参与恢复 */
  agentGroups?: SnapshotAgentGroup[]
}

/** 会话组结构清洗（P-20261003-68）：快照来自落盘 JSON（手改/旧版本可能带脏形状），
 *  恢复/采集端逐条清洗——id/name 非非空串或 sessionIds 非数组的条目剔除，成员
 *  归一为串表。纯函数导出供恢复端与单测共用 */
export function sanitizeSnapshotGroups(raw: unknown): SnapshotAgentGroup[] {
  if (!Array.isArray(raw)) return []
  const out: SnapshotAgentGroup[] = []
  for (const g of raw) {
    if (!g || typeof g !== 'object') continue
    const { id, name, sessionIds } = g as Partial<SnapshotAgentGroup>
    if (typeof id !== 'string' || !id || typeof name !== 'string' || !Array.isArray(sessionIds)) continue
    out.push({ id, name, sessionIds: sessionIds.filter((s): s is string => typeof s === 'string') })
  }
  return out
}

/** 键级值比较（P-20261002-8 脏键 diff 用）：JSON 语义按值比较、键序无关。
 *  服务端合并后的记录键序与 collect 字面量序不同，stringify 比较会误报
 *  「已变化」打穿零写，故手写递归而非序列化比对。collect 产出与服务端
 *  返回均为纯 JSON 值（无 undefined 循环引用面），递归有界 */
export function uiJsonValueEqual(a: unknown, b: unknown): boolean {
  if (a === b) return true
  if (a === null || b === null || typeof a !== typeof b) return false
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false
    return a.every((x, i) => uiJsonValueEqual(x, b[i]))
  }
  if (typeof a === 'object') {
    const ao = a as Record<string, unknown>
    const bo = b as Record<string, unknown>
    const aKeys = Object.keys(ao)
    if (aKeys.length !== Object.keys(bo).length) return false
    return aKeys.every(k => k in bo && uiJsonValueEqual(ao[k], bo[k]))
  }
  return false
}

/** 脏键 diff（P-20261002-8）：state 相对 base 逐顶层键比较，返回实际变化的
 *  键集合（无变化返回 null——调用方零写）。只比较 state 自身的键：base 里
 *  collect 不到的命名空间（agentTerminal/remoteConsole…）不进补丁，天然保留 */
export function diffChangedKeys(
  state: Record<string, unknown>,
  base: Record<string, unknown> | undefined,
): Record<string, unknown> | null {
  const b = base || {}
  let out: Record<string, unknown> | null = null
  for (const k of Object.keys(state)) {
    if (!uiJsonValueEqual(state[k], b[k])) {
      if (!out) out = {}
      out[k] = state[k]
    }
  }
  return out
}

/** 嵌套子字段基底回填（P-20261006-24）：NESTED_UISTATE_SUBFIELDS 表驱动的
 *  通用守卫——补丁携带注册表内命名空间但缺某子字段、且基底有该子字段时回填，
 *  防「携带父键缺子键 → 服务端整键替换丢子键」（钉选丢失根因模式的通用防线）。
 *  口径与原 fileTree.pinnedDirs 单键特判（P-97）逐位一致：`in` 判定补丁是否
 *  显式携带（显式携带以补丁为准，含显式 undefined）、基底无该子字段不注水、
 *  命名空间脏形状（非对象/数组）与 null 清键（null = 服务端清命名空间语义）
 *  一概不回填。纯函数导出供发送定稿/基底推进两侧与单测共用 */
export function backfillNestedSubfields(
  rec: Record<string, unknown>,
  base: Record<string, unknown> | undefined,
): Record<string, unknown> {
  if (!base) return rec
  let out: Record<string, unknown> | null = null
  for (const [key, subfields] of Object.entries(NESTED_UISTATE_SUBFIELDS)) {
    const patchNs = rec[key]
    if (!patchNs || typeof patchNs !== 'object' || Array.isArray(patchNs)) continue
    const baseNs = base[key]
    if (!baseNs || typeof baseNs !== 'object' || Array.isArray(baseNs)) continue
    const patch = patchNs as Record<string, unknown>
    const baseRec = baseNs as Record<string, unknown>
    let ns: Record<string, unknown> | null = null
    for (const sf of Object.keys(subfields)) {
      if (sf in patch) continue
      const v = baseRec[sf]
      if (v === undefined) continue
      if (!ns) ns = { ...patch }
      ns[sf] = v
    }
    if (ns) {
      if (!out) out = { ...rec }
      out[key] = ns
    }
  }
  return out || rec
}

export const useUIStateStore = defineStore('uiState', () => {
  const loading = ref(false)
  let saveTimer: ReturnType<typeof setTimeout> | null = null
  // 防抖窗口内待发送的键级补丁：每次 saveCurrentState 以「相对当前基底的完备
  // 变更集」整体替换待发内容——用户改了又改回 = 变更集收缩为空，天然零写
  let pendingPatch: { id: string; rec: Record<string, unknown> } | null = null
  // 即时写（saveXxx 族）失败未达的键（按实例聚合）：服务端没收到不丢用户
  // 动作——后续防抖冲刷与关页 forceSave 把这些键的当前内存值并进补丁重试，
  // 送达后清账。收集键（editor/layout…）的失败由 diff 相对未推进的基底自然
  // 重发覆盖，此处只兜 collect 不到的命名空间（bookmarks/snapshots 等）
  const unsentKeys: Record<string, Set<string>> = {}

  // 最近一次已知的服务端全量状态（内存快照）：脏键 diff 基线。读写分家
  //（P-20261225-1）后只在三处变化：①启动读取（loadState/loadInstanceState 经
  // useLayoutShell boot 接线；基线缺席时的读取器首读同属启动读取——非壳宿主
  // 首页等无 boot 接线，首个读取即建基线，见 getInstanceState 注）；②
  // alignBaseline（boot 恢复落定后对齐到本页初始现实）；③写入推进
  //（mergeKnownAll 按已发送补丁推进 + patchNamespaces 乐观推进）。基线在位后
  // 任何读取一律不触碰本表——否则启动对齐之后的迟到读取（restoreShareManagerOnce
  // 链等）会把基线改写成服务端状态，本页未改动键被当成本页变更随下次保存写回
  //（多标签页互踩，uistate-multitab e2e 两形态实证）；即时写采用乐观推进——
  // 写失败留下 unsentKeys 由关页 forceSave 兜底重试
  let lastKnownAll: Record<string, UIStateData> | null = null

  // 只取服务端状态、不触碰基线的只读路径（读写分家的读面唯一网络入口）。
  // 失败向上抛——静默吞掉会让基线误建空表/读取拿伪空，兜底口径由调用方定
  // （建基线侧失败不触碰基线，读取侧失败回落 null）
  async function fetchStateAll(): Promise<Record<string, UIStateData>> {
    // 后台恢复 UI 状态：失败仅写 Console，不打扰用户
    const res = await uiStateApi.get({ silent: true })
    return res.data || {}
  }

  // 加载全部 UI 状态并建立基线（启动读取语义，P-20261002-8 脏键 diff 的基线
  // 载体）：仅 boot 首读（useLayoutShell 接线 loadInstanceState）与单测直呼；
  // get*State 读取器走 fetchStateAll 只读路径，绝不改写基线。GET 失败保留
  // 原语义：基线不触碰（既有乐观推进不被失败冲掉），空表供调用方起步
  async function loadState(): Promise<Record<string, UIStateData>> {
    loading.value = true
    try {
      const all = await fetchStateAll()
      lastKnownAll = all
      return all
    } catch {
      return {}
    } finally {
      loading.value = false
    }
  }

  // 启动读取（建基线）并取当前实例记录：boot 首读专用入口——useLayoutShell
  // 的 bootstrap 接线走本函数保证启动基线仍被建立（读取器分家后 getInstanceState
  // 已只读化，建基线不能再搭读取器便车）
  async function loadInstanceState(): Promise<UIStateData | null> {
    const instanceStore = useInstanceStore()
    const id = instanceStore.currentInstanceId
    const all = await loadState()
    return (all[id] as UIStateData) || null
  }

  // 获取当前实例的 UI 状态（只读：绝不改写既有基线——需要服务端最新值的写端
  // 在写入前现读，resetLayoutState/saveFileTreePinnedDirs 同款；失败回落 null
  // 同原语义，读取器们按缺记录出默认值）。基线缺席（null）时的首读建立基线：
  // 首读=页面启动读取——建基线 boot 接线只在项目壳（loadInstanceState），首页等
  // 非壳宿主的首个读取（场景槽恢复链）即其启动首读，不建基线则随后的恢复回声
  // 写缺回填源，会把命名空间对侧槽剥掉（e2e ui-scene-slots ⑤ 实证：home 宿主
  // 写 homeOpen 抹掉 project 槽 open）。仅 null→建，基线在位后任何读取不再触碰
  //（形态①②不回归：启动对齐后的迟到读取改写不了基线）
  async function getInstanceState(): Promise<UIStateData | null> {
    const instanceStore = useInstanceStore()
    const id = instanceStore.currentInstanceId
    try {
      const all = await fetchStateAll()
      if (!lastKnownAll) lastKnownAll = all
      return (all[id] as UIStateData) || null
    } catch {
      return null
    }
  }

  /** 服务端合并的客户端镜像推进：补丁落定后按同样语义推进内存基底，后续
   *  diff 才能认定这些键「已同步」不再重发（零写的前提是基底保鲜）。推进前
   *  经 backfillNestedSubfields 表驱动回填（P-20261006-24，原 fileTree 单键
   *  特判 P-97 升维）：collect 面不含 fileTree.pinnedDirs，携带 fileTree 但
   *  不带钉选的推进（boot 对齐 alignBaseline / 防抖补丁回填）若照抄裸合并，
   *  会把基底里的钉选剥掉——后续携带 fileTree 的补丁经 finalize 从基底找不到
   *  钉选源即裸发，服务端整键替换丢钉选（e2e file-tree-pinned 重启持久用例
   *  实证：钉选落盘数秒后被下一页 boot 抹掉）。注册表内其他嵌套键同款保护 */
  function mergeKnownAll(id: string, rec: Record<string, unknown>) {
    if (!lastKnownAll) lastKnownAll = {}
    const cur = lastKnownAll[id] as Record<string, unknown> | undefined
    lastKnownAll[id] = { ...(cur || {}), ...backfillNestedSubfields(rec, cur) }
    const sent = unsentKeys[id]
    if (sent) {
      for (const k of Object.keys(rec)) sent.delete(k)
      if (sent.size === 0) delete unsentKeys[id]
    }
  }

  /** 发送前定稿：注册表内嵌套键（NESTED_UISTATE_SUBFIELDS）被携带但缺子字段
   *  时从基底补回——collect 只认得部分子字段（如 fileTree 的 expandedDirs/
   *  selectedFile），命名空间级替换会把专用写端维护的子键（fileTree.pinnedDirs
   *  钉选，P-97 语义）抹掉；写入方显式携带子字段时以它为准。
   *  P-20261006-24：原 fileTree 单键特判升维表驱动，现写端字段面下行为零变化 */
  function finalizeRecord(id: string, rec: Record<string, unknown>): Record<string, unknown> {
    return backfillNestedSubfields(rec, lastKnownAll?.[id] as Record<string, unknown> | undefined)
  }

  /** 补丁 + 兜底键并集组装：diff 变更集之外，把即时写失败未达的键的当前
   *  基底值一并带上（基底已乐观推进 = 最新 UI 真值），送达即清账 */
  function composeRecord(id: string, changed: Record<string, unknown>): Record<string, unknown> {
    const rec = finalizeRecord(id, changed)
    const sent = unsentKeys[id]
    if (!sent) return rec
    const base = (lastKnownAll?.[id] || {}) as Record<string, unknown>
    for (const k of sent) {
      if (!(k in rec) && k in base) rec[k] = base[k]
    }
    return rec
  }

  /** boot 基线对齐（P-20261002-8）：引导恢复落定后把内存基线推进到本页初始
   *  现实——恢复出的初始值不是本页的「变更」。服务端尚无记录时（全新实例/
   *  数据面清空）不对齐的后果：watcher 只盯变化、恢复无变化即无 auto-save，
   *  基线永远停在 boot 的空表，关页 diff 会把整套初始值当变更整包发出，
   *  回滚他页在本页存活期间的修改。只动内存不触发网络写；被对齐的键后续
   *  被真实修改时随补丁自然落库（按键自愈） */
  function alignBaseline(state: UIStateData) {
    const instanceStore = useInstanceStore()
    mergeKnownAll(instanceStore.currentInstanceId, state as Record<string, unknown>)
  }

  // 保存当前实例的状态（P-20261002-8 键级补丁）：相对最近已知服务端状态做
  // 脏键 diff，只发实际变更的顶层键——本页没动过的键绝不外发（多标签页下
  // A 页的 boot 旧值不再整包覆盖 B 页的新值），无变更零请求。
  // 必须键级补丁而非整记录替换：collectCurrentUIState 不含 remoteConsole /
  // agentTerminal 等其他命名空间，整记录替换会把它们静默抹掉（历史教训）
  function saveCurrentState(state: UIStateData) {
    const instanceStore = useInstanceStore()
    const id = instanceStore.currentInstanceId
    const changed = diffChangedKeys(state as Record<string, unknown>, lastKnownAll?.[id] as Record<string, unknown> | undefined)
    if (!changed) {
      // 改了又改回：待发集相对当前基底已不再是变更，作废（否则陈旧中间值
      // 会在防抖到期时照发）
      pendingPatch = null
      if (saveTimer) { clearTimeout(saveTimer); saveTimer = null }
      return
    }
    scheduleSave(id, changed)
  }

  // 防抖 500ms 冲刷键级补丁
  function scheduleSave(id: string, rec: Record<string, unknown>) {
    pendingPatch = { id, rec }
    if (saveTimer) clearTimeout(saveTimer)
    saveTimer = setTimeout(async () => {
      saveTimer = null
      const p = pendingPatch
      pendingPatch = null
      if (!p) return
      try {
        const rec = composeRecord(p.id, p.rec)
        await uiStateApi.patch({ [p.id]: rec }, { silent: true })
        mergeKnownAll(p.id, rec)
      } catch { /* silent */ }
    }, 500)
  }

  // beforeunload 时同步保存（键级补丁经 keepalive fetch——sendBeacon 只支持
  // POST，后端不再收 POST）
  function forceSaveCurrentState(state: UIStateData) {
    const instanceStore = useInstanceStore()
    const id = instanceStore.currentInstanceId
    try {
      const changed = diffChangedKeys(state as Record<string, unknown>, lastKnownAll?.[id] as Record<string, unknown> | undefined)
      // 本页零改动：什么都不发——boot 旧值不再整包覆盖，多标签下他页在本页
      // 存活期间的布局修改不被关页动作回滚（P-20261002-8 核心语义）。
      // 在途防抖补丁已被本次完备 diff 覆盖（同一基底），作废防半写
      if (!changed) {
        if (saveTimer) { clearTimeout(saveTimer); saveTimer = null }
        pendingPatch = null
        return
      }
      const rec = composeRecord(id, changed)
      if (saveTimer) { clearTimeout(saveTimer); saveTimer = null }
      pendingPatch = null
      // 卸载同步路径无法确认送达：不推进基底（unload 可能被未保存弹窗取消，
      // 误推进会让后续 diff 漏发）；失败键留在 unsentKeys 由存续会话兜底
      fetch('/api/ui-state', {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ [id]: rec }),
        keepalive: true,
      })
    } catch { /* silent-by-design: 关页同步保存路径，页面即将卸载无法再回告；失败键留在 unsentKeys 由存续会话兜底重试 */ }
  }

  /** 命名空间级即时补丁（saveXxx 低频写端共用）：只发携带的键，服务端浅合并
   *  保留其余命名空间；乐观推进内存基底（防 beforeunload 用陈旧基底把刚写的
   *  值抹回旧值），失败记入 unsentKeys 由关页 forceSave 兜底重试。
   *  发送面与 composeRecord 同口径定稿（P-20261006-24）：现 saveXxx 写端均发
   *  完备命名空间（定稿零变化），将来新写端漏子字段时由注册表兜底——须先
   *  定稿再推进基底，避免回填判定读到已推进的基底 */
  async function patchNamespaces(id: string, rec: Record<string, unknown>) {
    const finalized = finalizeRecord(id, rec)
    mergeKnownAll(id, finalized)
    try {
      await uiStateApi.patch({ [id]: finalized }, { silent: true })
    } catch {
      const sent = (unsentKeys[id] ||= new Set())
      for (const k of Object.keys(finalized)) sent.add(k)
    }
  }

  // ============== remoteConsole 命名空间（远程控制台视图专用） ==============

  /** 读取当前实例的远程控制台持久化状态（tabs + 分组 + 根级序 + 视图可见性 + 侧栏折叠） */
  async function getRemoteConsoleState(): Promise<{
    tabs: { hostId: string; sessionId: string; title: string; tmuxName?: string }[]
    groups: { id: string; name: string; hostIds: string[] }[]
    rootOrder: string[]
    open: boolean
    sidebarCollapsed: boolean
  }> {
    const state = await getInstanceState()
    return {
      tabs: state?.remoteConsole?.tabs || [],
      groups: state?.remoteConsole?.groups || [],
      rootOrder: Array.isArray(state?.remoteConsole?.rootOrder)
        ? state!.remoteConsole!.rootOrder! : [],
      open: !!state?.remoteConsole?.open,
      sidebarCollapsed: !!state?.remoteConsole?.sidebarCollapsed,
    }
  }

  /** 保存远程控制台状态（低频操作即时写，键级补丁只动 remoteConsole 字段）。
   *  persistOpen=false（P-20261114-4-S2 remote 槽随件评估落地）：首页 overlay 内嵌
   *  RemoteConsoleView 实例的 persistState 不落 open 子键——remoteConsole.open 的
   *  唯一读端是项目页 bootstrap 的 open+tabs>0 恢复守卫（首页 boot 不恢复远程
   *  视图），槽天然 project 槽；首页场景的开合回声会把项目场景未动的开态腐蚀进
   *  槽（跨场景越界）。缺 open 子键由 NESTED_UISTATE_SUBFIELDS 注册表从内存基底
   *  回填（backfillNestedSubfields），project 槽零影响；基底无 open（首次使用）
   *  则不注水，读取端 !! 归一 false */
  async function saveRemoteConsoleState(
    tabs: { hostId: string; sessionId: string; title: string; tmuxName?: string }[],
    groups: { id: string; name: string; hostIds: string[] }[],
    open: boolean,
    sidebarCollapsed: boolean,
    rootOrder: string[] = [],
    persistOpen = true,
  ) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, persistOpen
      ? { remoteConsole: { tabs, groups, rootOrder, open, sidebarCollapsed } }
      : { remoteConsole: { tabs, groups, rootOrder, sidebarCollapsed } })
  }

  // ============== agentTerminal 命名空间（智能体多会话终端：会话分组 + 侧栏折叠） ==============

  /** 读取当前实例的智能体持久化状态（groups 形状防御：脏数据/旧格式回落默认空表，
   *  非数组会让管理页 boot 阶段对 groups 的数组操作直接崩溃） */
  async function getAgentTerminalState(): Promise<{
    groups: { id: string; name: string; sessionIds: string[] }[]
    sidebarCollapsed: boolean
    collapsedProjects: string[]
    collapsedGroups: string[]
    projectOrder: string[]
    projectSessionOrder: Record<string, string[]>
    lastViewedSessionId: string
  }> {
    const state = await getInstanceState()
    const groups = state?.agentTerminal?.groups
    const sessionOrder = state?.agentTerminal?.projectSessionOrder
    return {
      groups: Array.isArray(groups) ? groups : [],
      sidebarCollapsed: !!state?.agentTerminal?.sidebarCollapsed,
      collapsedProjects: Array.isArray(state?.agentTerminal?.collapsedProjects)
        ? state!.agentTerminal!.collapsedProjects! : [],
      collapsedGroups: Array.isArray(state?.agentTerminal?.collapsedGroups)
        ? state!.agentTerminal!.collapsedGroups! : [],
      projectOrder: Array.isArray(state?.agentTerminal?.projectOrder)
        ? state!.agentTerminal!.projectOrder! : [],
      projectSessionOrder: sessionOrder && typeof sessionOrder === 'object' && !Array.isArray(sessionOrder)
        ? sessionOrder : {},
      lastViewedSessionId: typeof state?.agentTerminal?.lastViewedSessionId === 'string'
        ? state!.agentTerminal!.lastViewedSessionId! : '',
    }
  }

  /** 保存智能体状态（低频操作即时写，键级补丁只动 agentTerminal 字段） */
  async function saveAgentTerminalState(state: {
    groups: { id: string; name: string; sessionIds: string[] }[]
    sidebarCollapsed: boolean
    collapsedProjects: string[]
    collapsedGroups: string[]
    projectOrder: string[]
    projectSessionOrder: Record<string, string[]>
    lastViewedSessionId?: string
  }) {
    const instanceStore = useInstanceStore()
    // patchNamespaces 内乐观推进内存基底：防 beforeunload 用陈旧基底把刚写的
    // lastViewedSessionId 抹回旧值（原 saveAgentTerminalState 同款保证）
    await patchNamespaces(instanceStore.currentInstanceId, { agentTerminal: state })
  }

  // ============== 场景槽位（P-20261114-4-S2，notesView/dsh 开态分槽共用） ==============

  /** 场景槽位场景：'home' 读 homeOpen 槽 / 'project' 与 null（无路由环境、业务
   *  单测）读 open 槽——null 归 project 槽与 usePanelLayout 的 boot 守卫 scene=null
   *  不设防惯例一致，既有单测语义零变化 */
  type SceneSlotScene = 'home' | 'project' | null

  // ============== dshConsole 命名空间（dsh 控制台视图可见性） ==============

  /** 读取当前实例的 dsh 控制台持久化开关（scene='home' 读 homeOpen 槽，其余读
   *  open 槽——旧单槽值原位即 project 槽，向后兼容零迁移） */
  async function getDshConsoleOpen(scene: SceneSlotScene = null): Promise<boolean> {
    const state = await getInstanceState()
    return scene === 'home' ? !!state?.dshConsole?.homeOpen : !!state?.dshConsole?.open
  }

  /** 保存 dsh 控制台开关（低频操作即时写；键级补丁只动 dshConsole 字段）。
   *  按场景只携带本槽子键（另一槽由注册表 backfillNestedSubfields 从基底回填，
   *  命名空间整键替换不丢对侧槽位）——分支各写字面量键是 check:uistate-lanes
   *  writer 面提取惯例（计算键提取不到，见 uistate-lanes-lib.mjs 提取边界注） */
  async function saveDshConsoleOpen(open: boolean, scene: SceneSlotScene = null) {
    const instanceStore = useInstanceStore()
    if (scene === 'home') {
      await patchNamespaces(instanceStore.currentInstanceId, { dshConsole: { homeOpen: open } })
      return
    }
    await patchNamespaces(instanceStore.currentInstanceId, { dshConsole: { open } })
  }

  // ============== shareManager 命名空间（文件分享管理视图可见性 P-20261112-6-S3） ==============

  /** 读取当前实例的分享管理视图持久化开关（dshConsole 同款口径；旧存档无键 = false） */
  async function getShareManagerOpen(): Promise<boolean> {
    const state = await getInstanceState()
    return !!state?.shareManager?.open
  }

  /** 保存分享管理视图开关（低频操作即时写；键级补丁只动 shareManager 字段；
   *  patchNamespaces 乐观推进基底，同 dshConsole 纪律） */
  async function saveShareManagerOpen(open: boolean) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { shareManager: { open } })
  }

  // ============== notesView 命名空间（笔记独立视图可见性 P-20261112-6-S1） ==============

  /** 读取当前实例的笔记视图持久化开关（scene='home' 读 homeOpen 槽，其余读 open
   *  槽——dshConsole 同款分槽口径；旧存档无键 = false） */
  async function getNotesViewOpen(scene: SceneSlotScene = null): Promise<boolean> {
    const state = await getInstanceState()
    return scene === 'home' ? !!state?.notesView?.homeOpen : !!state?.notesView?.open
  }

  /** 保存笔记视图开关（低频操作即时写；键级补丁只动 notesView 字段）。
   *  按场景只携带本槽子键（saveDshConsoleOpen 同款分槽口径与字面量键惯例） */
  async function saveNotesViewOpen(open: boolean, scene: SceneSlotScene = null) {
    const instanceStore = useInstanceStore()
    if (scene === 'home') {
      await patchNamespaces(instanceStore.currentInstanceId, { notesView: { homeOpen: open } })
      return
    }
    await patchNamespaces(instanceStore.currentInstanceId, { notesView: { open } })
  }

  /** 读取当前实例的笔记活动篇（P-20261112-6-S2；旧存档无键/脏值 = ''——读取端
   *  loadList 保底选篇回落 updatedAt 首篇，向后兼容零迁移） */
  async function getNotesViewActiveId(): Promise<string> {
    const state = await getInstanceState()
    const raw = state?.notesView?.activeId
    return typeof raw === 'string' ? raw : ''
  }

  /** 保存笔记活动篇（select/createNote 成功即时写；键级补丁只动 notesView 字段
   *  ——open 子键由 backfillNestedSubfields 注册表从基底回填，命名空间整键替换
   *  不丢开态；patchNamespaces 乐观推进基底，同 notificationCenter 纪律） */
  async function saveNotesViewActiveId(activeId: string) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { notesView: { activeId } })
  }

  // ============== notesView 呈现态（面板 sidebarOpen/mode，P-20261112-6-S3） ==============

  /** 读取笔记面板呈现态（管理侧栏开合 + edit|preview 模式，一次 GET 同取双子键
   *  ——getRemoteConsoleState/getMonitorBoardLayout 同款合取读取器先例）。
   *  sidebarOpen null / mode '' = 旧存档无键或脏值，消费端回落出厂口径
   *  （sidebarOpen 窄屏默认收起、mode 回 'edit'），向后兼容零迁移 */
  async function getNotesViewPresentation(): Promise<{ sidebarOpen: boolean | null; mode: 'edit' | 'preview' | '' }> {
    const state = await getInstanceState()
    const rawSide = state?.notesView?.sidebarOpen
    const rawMode = state?.notesView?.mode
    return {
      sidebarOpen: typeof rawSide === 'boolean' ? rawSide : null,
      mode: rawMode === 'edit' || rawMode === 'preview' ? rawMode : '',
    }
  }

  /** 保存笔记面板侧栏开合（头部切换即时写；键级补丁只动 notesView 字段，
   *  open/activeId/mode 子键由注册表从基底回填不丢） */
  async function saveNotesViewSidebarOpen(sidebarOpen: boolean) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { notesView: { sidebarOpen } })
  }

  /** 保存笔记面板编辑/预览模式（头部切换即时写；键级补丁同上） */
  async function saveNotesViewMode(mode: 'edit' | 'preview') {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { notesView: { mode } })
  }

  // ============== dashboard 命名空间（项目仪表盘默认落点偏好 P-20261005-224） ==============

  /** 读取「进入项目默认落仪表盘」偏好（缺省 false = 历史行为，进项目落编辑器）。
   *  bootstrap 与设置分区共用同一读取口 */
  async function getDashboardLanding(): Promise<boolean> {
    const state = await getInstanceState()
    return !!state?.dashboard?.landing
  }

  /** 保存默认落点偏好（低频用户动作即时写；键级补丁只动 dashboard 字段） */
  async function saveDashboardLanding(landing: boolean) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { dashboard: { landing } })
  }

  // ============== layoutLock 命名空间（布局锁定 toggle P-20261003-180） ==============

  /** 保存布局锁定开关（低频用户动作即时写；键级补丁只动 layoutLock 字段；
   *  patchNamespaces 乐观推进基底——防 beforeunload 用陈旧基底把刚写的值抹回） */
  async function saveLayoutLocked(locked: boolean) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { layoutLock: { locked } })
  }

  // ============== railOrder 命名空间（活动栏面板手动序 P-20261003-252） ==============

  /** 保存活动栏 rail-top 手动序（拖拽重排低频即时写；键级补丁只动 railOrder
   *  字段；patchNamespaces 乐观推进基底——防 beforeunload 把刚写的序抹回） */
  async function saveRailTopOrder(railTop: string[]) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { railOrder: { railTop } })
  }

  // ============== monitorBoard 命名空间（值班大屏卡片类目布局 P-20261004-18） ==============

  /** 读取值班大屏卡片类目布局（顺序 + 隐藏集）；形状防御同其他命名空间读取
   *  器——非数组/脏条目整键回落空（= 未定制/全显示），已知 id 收敛在
   *  utils/monitorBoardLayout 的 normalize*（宿主恢复链再滤） */
  async function getMonitorBoardLayout(): Promise<{ cardOrder: string[]; hiddenCards: string[] }> {
    const state = await getInstanceState()
    const order = state?.monitorBoard?.cardOrder
    const hidden = state?.monitorBoard?.hiddenCards
    return {
      cardOrder: Array.isArray(order) ? order.filter((x): x is string => typeof x === 'string') : [],
      hiddenCards: Array.isArray(hidden) ? hidden.filter((x): x is string => typeof x === 'string') : [],
    }
  }

  /** 保存值班大屏卡片类目布局（拖拽重排/显隐切换低频即时写；键级补丁只动
   *  monitorBoard 字段；patchNamespaces 乐观推进基底——防 beforeunload 把刚
   *  写的布局抹回旧值）。cardOrder 空数组 = 未定制（读取端 normalize 回落 null） */
  async function saveMonitorBoardLayout(cardOrder: string[], hiddenCards: string[]) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { monitorBoard: { cardOrder, hiddenCards } })
  }

  // ============== notificationCenter 命名空间（未读分界线 P-20261003-259） ==============

  /** 读取上次查看通知中心时点（ms）；缺失/脏值回落 0 = 尚无基线（首次使用/
   *  旧数据面不显示分界线，关闭一次面板后自然生效） */
  async function getNotificationLastSeenAt(): Promise<number> {
    const state = await getInstanceState()
    const raw = state?.notificationCenter?.lastSeenAt
    return typeof raw === 'number' && Number.isFinite(raw) && raw > 0 ? raw : 0
  }

  /** 保存上次查看时点（面板关闭低频即时写；键级补丁只动 notificationCenter
   *  字段；patchNamespaces 乐观推进基底——防 beforeunload 用陈旧基底把刚写的
   *  时点抹回旧值） */
  async function saveNotificationLastSeenAt(lastSeenAt: number) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { notificationCenter: { lastSeenAt } })
  }

  // ============== sync 命名空间（同步中心配置记忆 P-20261023-1） ==============

  /** 读取上次手动同步的配置（方向/对端集/项目集/上下文集）；形状防御同其他
   *  命名空间读取器——脏字段剔除，全脏回落 null = 无「重跑上次」 */
  async function getSyncPrefs(): Promise<{
    direction?: 'pull' | 'push'
    peers?: string[]
    projects?: string[]
    contexts?: string[]
  } | null> {
    const state = await getInstanceState()
    const raw = state?.sync
    if (!raw || typeof raw !== 'object') return null
    const dir = raw.direction === 'pull' || raw.direction === 'push' ? raw.direction : undefined
    const strArr = (v: unknown): string[] | undefined =>
      Array.isArray(v) && v.every(x => typeof x === 'string') ? (v as string[]) : undefined
    const out = {
      direction: dir,
      peers: strArr(raw.peers),
      projects: strArr(raw.projects),
      contexts: strArr(raw.contexts),
    }
    if (!out.direction && !out.peers) return null
    return out
  }

  /** 保存同步配置记忆（手动同步发起时低频即时写；patchNamespaces 乐观推进
   *  基底，同 notificationCenter 纪律） */
  async function saveSyncPrefs(prefs: {
    direction: 'pull' | 'push'
    peers: string[]
    projects: string[]
    contexts: string[]
  }) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { sync: prefs })
  }

  // ============== conflictAgent 命名空间（冲突 agent 派单模板记忆 P-20261008-10） ==============

  /** 读取冲突委派模板记忆；缺省/脏值回落 '' = 无记忆（弹层回 i18n 实时派生
   *  默认模板，语言切换跟随 locale 无「播种语言凝固」，useAgentTaskTemplates
   *  同哲学）。'' 与「未存过」同形是刻意口径：空模板发起（placeholder 明示
   *  「留空 = 只携带路径与上下文」）是临时态而非偏好措辞，不记忆 */
  async function getConflictAgentTemplate(): Promise<string> {
    const state = await getInstanceState()
    const raw = state?.conflictAgent?.template
    return typeof raw === 'string' ? raw : ''
  }

  /** 保存冲突委派模板记忆（弹层发起/恢复默认时低频即时写；patchNamespaces
   *  乐观推进基底，同 notificationCenter 纪律）；'' = 清记忆（恢复默认链用） */
  async function saveConflictAgentTemplate(template: string) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { conflictAgent: { template } })
  }

  // ============== 布局重置（P-20261002-74：一键写回出厂默认） ==============

  /** 一键重置布局：当前实例记录的 layout/fileTree 键级补丁写回出厂默认并即时
   *  落盘（PATCH 键级补丁——编辑器标签/智能体会话等其他命名空间与其它实例
   *  由服务端合并原样保留）。立即写不等防抖——防重置后马上刷新时乱布局从
   *  服务端陈旧快照复活。fileTree.pinnedDirs 不随重置清除（P-20261002-97 对齐
   *  P-74 语义）：重置的范围是「布局自救」（面板/宽高/树展开——展开态是会话性
   *  的，收起了随时可再点开），钉选是用户策展的收藏数据（内容非布局，同编辑器
   *  标签被 P-74 显式保留的边界哲学），误清等于替用户删收藏。钉选来源=写入前
   *  现读服务端记录（P-20261225-1 读写分家后读取不再顺带刷新基线，不能靠基线
   *  兜底拿他页新钉选；读失败回落内存基线兜底）——FileTreeView.persistPins
   *  先读后并写同款 */
  async function resetLayoutState(defaults: { layout: UIStateData['layout']; fileTree: UIStateData['fileTree'] }) {
    const instanceStore = useInstanceStore()
    const id = instanceStore.currentInstanceId
    const fresh = await getInstanceState()
    const prevPins = fresh?.fileTree?.pinnedDirs
      ?? (lastKnownAll?.[id] as UIStateData | undefined)?.fileTree?.pinnedDirs
    const fileTree: UIStateData['fileTree'] = {
      expandedDirs: defaults.fileTree?.expandedDirs || [],
      selectedFile: defaults.fileTree?.selectedFile || '',
      ...(prevPins ? { pinnedDirs: prevPins } : {}),
    }
    await patchNamespaces(id, { layout: defaults.layout, fileTree })
  }

  // ============== fileTree.pinnedDirs 命名空间字段（文件树常用目录钉选） ==============

  /** 读取文件树钉选（projectId -> 有序路径表）；形状防御同 agentTerminal：
   *  脏数据/旧格式回落空表，非数组值整键剔除（防宿主对列表的数组操作崩溃） */
  async function getFileTreePinnedDirs(): Promise<Record<string, string[]>> {
    const state = await getInstanceState()
    const raw = state?.fileTree?.pinnedDirs
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
    const out: Record<string, string[]> = {}
    for (const [pid, list] of Object.entries(raw)) {
      if (Array.isArray(list)) out[pid] = list.filter((x): x is string => typeof x === 'string')
    }
    return out
  }

  /** 保存文件树钉选（低频用户动作即时写，键级补丁只动 fileTree 字段）；
   *  同命名空间整键替换不能只发 pins——expandedDirs/selectedFile 取写入前现读
   *  的服务端记录（P-20261225-1 读写分家后读取不再顺带刷新基线，FileTreeView.
   *  persistPins 先读后并写同款），读失败回落内存基线兜底；patchNamespaces
   *  乐观推进基底（防 beforeunload 用陈旧基底把刚写的钉选抹回旧值） */
  async function saveFileTreePinnedDirs(pinnedDirs: Record<string, string[]>) {
    const instanceStore = useInstanceStore()
    const id = instanceStore.currentInstanceId
    const fresh = await getInstanceState()
    const prevFileTree = fresh?.fileTree
      ?? (lastKnownAll?.[id] as UIStateData | undefined)?.fileTree
    await patchNamespaces(id, {
      fileTree: {
        expandedDirs: prevFileTree?.expandedDirs || [],
        selectedFile: prevFileTree?.selectedFile || '',
        pinnedDirs,
      },
    })
  }

  // ============== taskRunner 命名空间（任务面板运行历史置顶 + 一键重跑） ==============

  /** 读取运行历史条目列表（新→旧）；形状防御同 agentTerminal——非条目形状
   *  （含旧版 `source::cwd::name` 字符串键）一律丢弃，由后续运行自然重建 */
  async function getTaskRunnerRecent(): Promise<TaskRunEntry[]> {
    const state = await getInstanceState()
    const recent = state?.taskRunner?.recent
    if (!Array.isArray(recent)) return []
    return recent.filter(
      (x): x is TaskRunEntry =>
        !!x &&
        typeof x === 'object' &&
        typeof x.at === 'number' &&
        !!x.task &&
        typeof x.task === 'object' &&
        typeof x.task.source === 'string' &&
        typeof x.task.name === 'string' &&
        typeof x.task.command === 'string' &&
        typeof x.task.cwd === 'string',
    )
  }

  /** 保存运行历史条目列表（低频即时写；键级补丁只动 taskRunner 字段） */
  async function saveTaskRunnerRecent(recent: TaskRunEntry[]) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { taskRunner: { recent } })
  }

  // ============== snapshots 命名空间（工作现场存档点 P-20261002-84） ==============

  /** 读取当前实例的工作现场存档表（projectId → 快照列表，新→旧）；形状防御
   *  同 getFileTreePinnedDirs：脏数据/旧格式整键/整条剔除（防宿主对列表的
   *  数组操作与渲染崩溃） */
  async function getWorkspaceSnapshots(): Promise<Record<string, WorkspaceSnapshot[]>> {
    const state = await getInstanceState()
    const raw = state?.snapshots
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
    const out: Record<string, WorkspaceSnapshot[]> = {}
    for (const [pid, list] of Object.entries(raw)) {
      if (!Array.isArray(list)) continue
      out[pid] = list.filter((s): s is WorkspaceSnapshot =>
        !!s && typeof s === 'object'
        && typeof (s as WorkspaceSnapshot).id === 'string'
        && typeof (s as WorkspaceSnapshot).name === 'string'
        && Array.isArray((s as WorkspaceSnapshot).editor?.openFiles))
    }
    return out
  }

  /** 保存工作现场存档表（低频用户动作即时写；键级补丁只动 snapshots 字段） */
  async function saveWorkspaceSnapshots(snapshots: Record<string, WorkspaceSnapshot[]>) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { snapshots })
  }

  // ============== bookmarks 命名空间（编辑器书签锚 P-20261002-131） ==============

  /** 读取当前实例的编辑器书签表（projectId → 文件路径 → 书签记录表）；形状防御同
   *  getWorkspaceSnapshots：脏数据/旧格式整键/整表剔除，条目收编交给
   *  utils/bookmarkAnchor.normalizeBookmarkRecords（旧纯行号 number[] 与新记录
   *  { line, anchor? } 双形态、正整数行号、去重升序、锚归一截断——写入方恒写
   *  合法形状，此处兜手改 JSON 的脏形状与旧格式数据面） */
  async function getEditorBookmarks(): Promise<Record<string, Record<string, BookmarkRecord[]>>> {
    const state = await getInstanceState()
    const raw = state?.bookmarks
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
    const out: Record<string, Record<string, BookmarkRecord[]>> = {}
    for (const [pid, files] of Object.entries(raw)) {
      if (!files || typeof files !== 'object' || Array.isArray(files)) continue
      const fileOut: Record<string, BookmarkRecord[]> = {}
      for (const [p, list] of Object.entries(files)) {
        if (!Array.isArray(list)) continue
        const recs = normalizeBookmarkRecords(list as Array<BookmarkRecord | number>)
        if (recs.length > 0) fileOut[p] = recs
      }
      out[pid] = fileOut
    }
    return out
  }

  /** 保存编辑器书签表（toggle 即时写 / 行漂移与重锚防抖写；键级补丁只动 bookmarks
   *  字段） */
  async function saveEditorBookmarks(bookmarks: Record<string, Record<string, BookmarkRecord[]>>) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { bookmarks })
  }

  // ============== diffComments 命名空间（diff 审阅留言 P-20261003-279） ==============

  /** 读取当前实例的 diff 审阅留言表（projectId → 文件路径 → 留言列表）；形状
   *  防御同 getEditorBookmarks：脏数据/旧格式整键/整表剔除，单文件条目级收紧
   *  在 utils/diffComments.normalizeDiffComments（写入方恒写合法形状，此处兜
   *  手改 JSON 的脏形状） */
  async function getDiffComments(): Promise<Record<string, Record<string, DiffComment[]>>> {
    const state = await getInstanceState()
    const raw = state?.diffComments
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
    const out: Record<string, Record<string, DiffComment[]>> = {}
    for (const [pid, files] of Object.entries(raw)) {
      if (!files || typeof files !== 'object' || Array.isArray(files)) continue
      const fileOut: Record<string, DiffComment[]> = {}
      for (const [p, list] of Object.entries(files)) {
        const norm = normalizeDiffComments(list)
        if (norm.length > 0) fileOut[p] = norm
      }
      if (Object.keys(fileOut).length > 0) out[pid] = fileOut
    }
    return out
  }

  /** 保存 diff 审阅留言表（增删改/勾选即时写、漂移和解防抖写；键级补丁只动
   *  diffComments 字段） */
  async function saveDiffComments(diffComments: Record<string, Record<string, DiffComment[]>>) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { diffComments })
  }

  // ============== editorPrefs 命名空间（Markdown 模式偏好 P-20261003-18） ==============

  /** 读取 Markdown 模式偏好；形状防御同其他命名空间读取器——非法值回落
   *  undefined（= 无记录，宿主保留 split 默认，不写记录） */
  async function getEditorMdModePreference(): Promise<EditorMdMode | undefined> {
    const state = await getInstanceState()
    const raw = state?.editorPrefs?.mdMode
    return raw === 'source' || raw === 'preview' || raw === 'split' ? raw : undefined
  }

  /** 保存 Markdown 模式偏好（模式切换即时写；键级补丁只动 editorPrefs 字段） */
  async function saveEditorMdModePreference(mdMode: EditorMdMode) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { editorPrefs: { mdMode } })
  }

  // ============== editor 命名空间（布局恢复剔除落盘 P-20261213-1） ==============

  /** 布局恢复剔除后的清单落盘（低频即时写）：恢复链核实打开清单后只对确有
   *  剔除的子键补发 editor 键级补丁（未携带子字段经注册表回填基底，其余布局
   *  零触碰）；patchNamespaces 乐观推进基底，防关页用陈旧基底把刚清理的
   *  死条目抹回旧值（回潮即下轮恢复重打 404） */
  async function saveEditorPrunedLayout(patch: { openFiles?: string[]; activeIndex?: number; splitFiles?: string[]; splitActiveFile?: string }) {
    const instanceStore = useInstanceStore()
    await patchNamespaces(instanceStore.currentInstanceId, { editor: patch })
  }

  // ============== agentTaskTemplates 命名空间（智能体任务模板 P-20261002-16） ==============

  /** 读取用户定制的任务模板表；null = 未定制（消费端回落出厂预置，不落盘）。
   *  形状防御同其他命名空间读取器：脏数据/旧格式整键剔除（防宿主对列表的
   *  数组操作与渲染崩溃），条目字段逐个收字符串 */
  async function getAgentTaskTemplates(): Promise<AgentTaskTemplate[] | null> {
    const state = await getInstanceState()
    const raw = state?.agentTaskTemplates?.items
    if (raw === undefined || raw === null) return null
    if (!Array.isArray(raw)) return null
    const out: AgentTaskTemplate[] = []
    for (const t of raw) {
      if (!t || typeof t !== 'object') continue
      const { id, name, prompt } = t as Partial<AgentTaskTemplate>
      if (typeof id !== 'string' || !id || typeof name !== 'string' || typeof prompt !== 'string') continue
      out.push({ id, name, prompt })
    }
    return out
  }

  /** 保存任务模板表（管理面增删改/排序即时写，浅合并只动 agentTaskTemplates 字段）；
   *  同步内存合并基底（同 saveAgentTerminalState 注释：防 beforeunload 用陈旧
   *  基底把刚写的模板抹回旧值） */
  async function saveAgentTaskTemplates(items: AgentTaskTemplate[]) {
    const instanceStore = useInstanceStore()
    const id = instanceStore.currentInstanceId
    let all: Record<string, UIStateData>
    try {
      const res = await uiStateApi.get({ silent: true })
      all = res.data || {}
    } catch {
      all = {}
    }
    all[id] = { ...(all[id] || {}), agentTaskTemplates: { items } }
    if (lastKnownAll) {
      lastKnownAll[id] = { ...(lastKnownAll[id] || {}), agentTaskTemplates: { items } }
    }
    try {
      await uiStateApi.update(all, { silent: true })
    } catch { /* silent */ }
  }

  return {
    loading,
    loadState,
    loadInstanceState,
    getInstanceState,
    saveCurrentState,
    forceSaveCurrentState,
    alignBaseline,
    getRemoteConsoleState,
    saveRemoteConsoleState,
    getAgentTerminalState,
    saveAgentTerminalState,
    getDshConsoleOpen,
    getNotesViewOpen,
    getNotesViewActiveId,
    getNotesViewPresentation,
    getShareManagerOpen,
    getDashboardLanding,
    saveDashboardLanding,
    saveEditorPrunedLayout,
    saveDshConsoleOpen,
    saveNotesViewOpen,
    saveNotesViewActiveId,
    saveNotesViewSidebarOpen,
    saveNotesViewMode,
    saveShareManagerOpen,
    saveLayoutLocked,
    saveRailTopOrder,
    getMonitorBoardLayout,
    saveMonitorBoardLayout,
    getNotificationLastSeenAt,
    saveNotificationLastSeenAt,
    getSyncPrefs,
    saveSyncPrefs,
    getConflictAgentTemplate,
    saveConflictAgentTemplate,
    resetLayoutState,
    getTaskRunnerRecent,
    saveTaskRunnerRecent,
    getFileTreePinnedDirs,
    saveFileTreePinnedDirs,
    getWorkspaceSnapshots,
    saveWorkspaceSnapshots,
    getEditorBookmarks,
    saveEditorBookmarks,
    getDiffComments,
    saveDiffComments,
    getEditorMdModePreference,
    saveEditorMdModePreference,
    getAgentTaskTemplates,
    saveAgentTaskTemplates,
  }
})
