<script setup lang="ts">
import { onMounted, ref, computed, watch } from 'vue'
import { useRouter } from 'vue-router'
import { NCheckbox, NDropdown, NIcon, NModal } from 'naive-ui'
import { WarningOutline } from '@vicons/ionicons5'
import { useProjectStore, type Project } from '../../stores/project'
import { useLockStore } from '../../stores/lock'
import { fetchAheadBehindMap } from '../../utils/aheadBehind'
import { useI18n } from '../../composables/useI18n'
import { useProjectActions } from '../../composables/useProjectActions'
import { useFetchAll } from '../../composables/useFetchAll'
import { useHomeProjects } from '../../composables/useHomeProjects'
import { useHomeBuildInfo } from '../../composables/useHomeBuildInfo'
import { useHomeGlobalListeners } from '../../composables/useHomeGlobalListeners'
import { restoreDshConsoleOnce, usePanelLayout } from '../../composables/usePanelLayout'
import SettingsModal from '../../components/settings/SettingsModal.vue'
import AddProjectDialog from '../../components/home/AddProjectDialog.vue'
import CloneModal from '../../components/layout/CloneModal.vue'
import PathInput from '../../components/common/PathInput.vue'
import RemoteConsoleOverlay from '../../components/remote/RemoteConsoleOverlay.vue'
import AgentTerminal from '../../components/agent/AgentTerminal.vue'
import NotesView from '../notes/NotesView.vue'
import DshConsoleView from '../../components/tools/DshConsoleView.vue'
import HomeHeader from '../../components/home/HomeHeader.vue'
import HomeProjectList from '../../components/home/HomeProjectList.vue'
import CloneStatusBar from '../../components/home/CloneStatusBar.vue'
import LocaleSuggestBar from '../../components/home/LocaleSuggestBar.vue'
import MorningBriefCard from '../../components/home/MorningBriefCard.vue'
import HomeVersionModal from '../../components/home/HomeVersionModal.vue'
import HelpCenter from '../../components/help/HelpCenter.vue'
import ShortcutsHelp from '../../components/common/ShortcutsHelp.vue'

const router = useRouter()
const projectStore = useProjectStore()
const showShortcutsHelp = ref(false)
const showHelpCenter = ref(false)
const lockStore = useLockStore()
const { t } = useI18n()
// showCloneModal：空态「从 URL 克隆项目」次级入口的开关（复用项目页 CloneModal，只持开关）
const { showSettingsModal, showCloneModal } = useProjectActions(() => [])

// 克隆状态条点击重开（P-20261003-58）：携带 taskId 重开 CloneModal 附加进度
// 视图（CloneProgressWS 按 taskId 幂等重连）；常规克隆入口必须先清附加目标，
// 防残留 taskId 误触发重连
const attachCloneTaskId = ref('')
function openCloneTask(taskId: string) {
  attachCloneTaskId.value = taskId
  showCloneModal.value = true
}
function openCloneModal() {
  attachCloneTaskId.value = ''
  showCloneModal.value = true
}

const showAddModal = ref(false)

// dsh 控制台（首页浮层）：与项目页共用 usePanelLayout 单例状态——
// 视图内部关闭（Esc/×）直接写 layout.showDshConsole；开状态 watch 懒挂载保活
const panelLayout = usePanelLayout()
// immediate（P-20261106-4）：showDshConsole 是 usePanelLayout 模块级状态，项目页
// 打开后回首页重挂组件时已为 true——无「变化」可触发 watch，首页浮层空壳
const dshEverOpened = ref(false)
watch(() => panelLayout.showDshConsole.value, (v) => { if (v) dshEverOpened.value = true }, { immediate: true })

const loading = ref(true)
const loadFailed = ref(false)
const aheadBehindMap = ref<Record<string, { ahead: number; behind: number }>>({})

// 版本信息（useHomeBuildInfo：拉取 + 弹窗开关 + 复制）
const { buildInfo, showVersionModal, fetchBuildInfo, copyCommitId } = useHomeBuildInfo()

// 版本弹窗入口 = 左上 logo（P-20261107-1）：原工具条最左版本徽章与目的地图标族
// 视觉不同类，收敛后版本信息只在状态栏右下与设置→关于两路常驻。handler 写在
// .home-logo 调用点外层——AppLogo 是纯 SVG 零交互组件（全仓多处复用，含本弹窗
// 头部/远程控制台/设置关于页），交互进组件内会连带漂移
function openVersionFromLogo() {
  // buildInfo 未载（静默请求失败/竞态）时顺手重拉，防「点了没反应」死点击——
  // 弹窗 :show 是 showVersionModal && !!buildInfo 双条件，拉到即现
  if (!buildInfo.value) void fetchBuildInfo()
  showVersionModal.value = true
}

// 刷新期间允许立即打开项目。旧请求迟到时不能盖掉更新的徽标。
let badgeRequest = 0
async function fetchAllAheadBehind() {
  const request = ++badgeRequest
  // 批量接口一次拉全项目（旧实现 N 个请求扇出；旧版本对端 404 时自动退回扇出）；
  // 冻结项目在 fetchAheadBehindMap 内跳过（服务端批量端点同样跳过，双保险）
  const projects = projectStore.projects
  const badges = projects.length ? await fetchAheadBehindMap(projects) : {}
  if (request === badgeRequest) aheadBehindMap.value = badges
}

// 一键全部拉取（P-20261002-41）：批量链路在 useFetchAll 共享封装（P-20261003-309
// 自此抽出，命令面板「Fetch 全部项目」同源复用）；此处只挂首页侧的 ahead/behind
// 刷新回调（fetch 后项目卡徽章随项目清单刷新联动更新）
const { fetchingAll, fetchAllProjects } = useFetchAll({ refreshAheadBehind: fetchAllAheadBehind })

// 列表返回即撤下骨架，Git 进度独立更新；后台保鲜不打断搜索与焦点。
async function loadProjects() {
  if (!projectStore.projects.length) loading.value = true
  try {
    await projectStore.fetchProjects()
    loadFailed.value = false
    void fetchAllAheadBehind()
  } catch {
    // HTTP 拦截器负责报错，首次加载失败时保留重试入口。
    loadFailed.value = true
  } finally {
    loading.value = false
  }
}

function enterProject(projectId: string) {
  // 记录最近打开
  rememberOpened(projectId)
  // 显式选择打标：Layout 挂载时 uiState 恢复流程不得覆盖（Bug：进 A 跳 B）
  projectStore.selectProjectExplicit(projectId)
  router.push({ name: 'project' })
}

// 删除确认流与重新定位流都在 useHomeProjects 内；完成后联动 ahead/behind 刷新
const {
  searchQuery, sortMode, filteredProjects, groupedProjects, rememberOpened,
  showRemoveConfirm, removeProjectName,
  removeSessionTotal, removeSessionRunning,
  removeResidentAgents, closeResidentAgents,
  openRemoveConfirm, confirmRemoveProject,
  showRelocateModal, relocateProjectName, relocateNewPath, relocating,
  openRelocateModal, confirmRelocateProject,
  setProjectFrozen, setProjectLocked,
} = useHomeProjects()

// 项目卡右键菜单：重新定位（P-12）+ 冻结/解冻（P-20261003-9）+
// 硬锁锁定/解锁（P-20261004-3），按目标状态动态出键
const cardContextShow = ref(false)
const cardContextX = ref(0)
const cardContextY = ref(0)
const cardContextTarget = ref<Project | null>(null)
const cardContextOptions = computed(() => [
  { key: 'relocate', label: t('home.relocate') },
  {
    key: 'freeze',
    label: cardContextTarget.value?.frozen === true
      ? t('project.frozen.menuUnfreeze')
      : t('project.frozen.menuFreeze'),
  },
  {
    key: 'lock',
    label: cardContextTarget.value?.locked === true
      ? t('project.locked.menuUnlock')
      : t('project.locked.menuLock'),
  },
])

function openCardContext(project: Project, ev: MouseEvent) {
  cardContextTarget.value = project
  // 按钮（含键盘激活）锚定在自身下缘，右键保留指针位置。
  const anchor = ev.type === 'click' ? (ev.currentTarget as HTMLElement).getBoundingClientRect() : null
  cardContextX.value = anchor?.left ?? ev.clientX
  cardContextY.value = anchor?.bottom ?? ev.clientY
  cardContextShow.value = true
}

function handleCardContextSelect(key: string | number) {
  cardContextShow.value = false
  if (key === 'relocate' && cardContextTarget.value) {
    const p = cardContextTarget.value
    openRelocateModal(p.id, p.name, p.path)
  } else if (key === 'freeze' && cardContextTarget.value) {
    const p = cardContextTarget.value
    // 冻结/解冻立即生效（可逆）：完成后联动 ahead/behind 刷新（探测范围随冻结态变化）
    void setProjectFrozen(p.id, p.name, p.frozen !== true, fetchAllAheadBehind)
  } else if (key === 'lock' && cardContextTarget.value) {
    const p = cardContextTarget.value
    // 硬锁锁定（confirm 影响面清单）/解锁（二次确认）：写面开合即改即生效
    void setProjectLocked(p.id, p.name, p.locked !== true)
  }
}

onMounted(() => {
  void loadProjects()
  fetchBuildInfo() // 不依赖项目数据，并行获取
  // 更新检查不在此处做（P-20261109-6）：首页挂载即查的旁路曾绕过「自动检查更新」
  // 开关（关了照查），且与 App 层 updateCheck store 的启动首查重复请求、每浏览器
  // 会话重复入账「发现新版本」通知——自动检查统一收口 store（开关门控 + 按版本去重）
  // 刷新后恢复上次的 dsh 控制台浮层开关；notes 开态恢复已由 NotesView 宿主
  // onMounted 先行发起（P-20261112-6-S1），本调用加入同一恢复链（notes 先、dsh 后）
  void restoreDshConsoleOnce()
})

// 监听解锁：isLocked 从 true → false 时，刷新项目列表 + ahead/behind
// HomeView 始终挂载（LockScreenOverlay 只是覆盖层），解锁不会重新触发 onMounted
watch(() => lockStore.isLocked, (newVal, oldVal) => {
  if (newVal && !oldVal) {
    // 锁定时关闭设置弹窗，避免 Naive UI NModal 的 focus trap 阻止
    // LockScreenOverlay 的密码框获焦，导致用户无法输入密码
    showSettingsModal.value = false
  } else if (oldVal && !newVal) {
    // 仅处理 true → false 的解锁转换，避免首次 checkStatus 通过时与 onMounted 重复
    void loadProjects()
    // 锁定态挂载时 settings 请求被 423 拒（silent），buildInfo 一直是 null——
    // 版本弹窗（logo 入口 + :show="showVersionModal && !!buildInfo" 双条件）开不出来，解锁后需补拉
    fetchBuildInfo()
  }
})

// 全局监听（锁定快捷键 / 设置与帮助事件 / 项目变化联动）抽至组合式
useHomeGlobalListeners({
  showSettingsModal,
  showHelpCenter,
  onShortcutsHelp: () => { showShortcutsHelp.value = true },
  onProjectsChanged: loadProjects,
})

</script>

<template>
  <div class="home-root">
    <HomeHeader
      @about="openVersionFromLogo"
      @add="showAddModal = true"
      @settings="showSettingsModal = true"
      @help="showHelpCenter = true"
      @shortcuts="showShortcutsHelp = true"
    />

    <!-- 进行中克隆任务常驻指示条（P-20261003-58）：有任务才出现，点击重开
         CloneModal 进度视图（关弹窗后「还在跑吗」的常驻可见面） -->
    <CloneStatusBar @open="openCloneTask" />

    <!-- 首跑浏览器语言建议条（P-20261002-113）：仅首跑（无 locale 存储）且浏览器
         主语言非 zh 时出现一次，切换/保持后永不再现；中文用户零打扰 -->
    <LocaleSuggestBar />

    <main
      class="home-content"
      :class="{ 'few-projects': projectStore.projects.length <= 2 }"
    >
      <MorningBriefCard @enter="enterProject" />
      <HomeProjectList
        v-model:search="searchQuery"
        v-model:sort="sortMode"
        :loading="loading"
        :failed="loadFailed"
        :groups="groupedProjects"
        :shown="filteredProjects.length"
        :total="projectStore.projects.length"
        :fetching-all="fetchingAll"
        :ahead-behind="aheadBehindMap"
        @retry="loadProjects"
        @add="showAddModal = true"
        @clone="openCloneModal"
        @help="showHelpCenter = true"
        @fetch-all="fetchAllProjects"
        @enter="enterProject"
        @remove="p => openRemoveConfirm(p.id, p.name, p.path)"
        @relocate="p => openRelocateModal(p.id, p.name, p.path)"
        @context="openCardContext"
      />
    </main>

    <!-- 添加项目弹窗（与 Layout 左侧工具栏共享同一组件，保证功能一致） -->
    <AddProjectDialog
      v-model:show="showAddModal"
      @added="fetchAllAheadBehind"
    />

    <!-- 从 URL 克隆（空态次级入口复用项目页 CloneModal；成功后刷新卡片列表；
         attach-task-id 供状态条点击重开时附加进度视图） -->
    <CloneModal
      v-model:show="showCloneModal"
      :attach-task-id="attachCloneTaskId"
      @cloned="loadProjects"
    />

    <!-- 远程控制台全屏 overlay（不进项目直接使用；开态绑共享 showRemoteConsole，
         P-20261114-4-S1 收敛进 per-scene 快照） -->
    <RemoteConsoleOverlay v-model:show="panelLayout.showRemoteConsole.value" />

    <!-- dsh 控制台（首页浮层，与项目页主区视图同一组件：懒挂载保活，
         iframe 经回环反代嵌入 dsh Web UI；自带头部含关闭/Esc） -->
    <DshConsoleView
      v-if="dshEverOpened"
      v-show="panelLayout.showDshConsole.value"
      :maximizable="false"
      class="dsh-console-home"
    />

    <!-- 智能体（系统级多会话终端；home 以全屏 overlay 呈现 docked 管理页，
         悬浮窗/悬浮条 Teleport 常驻；组件全局唯一，路由间互斥挂载） -->
    <AgentTerminal context="home" />

    <!-- 笔记独立视图（P-20261108-2，首页近全屏 overlay 形态；Esc/头部 × 关闭，
         与项目页主区形态共用 usePanelLayout 开态与 NotesPanel 主体） -->
    <NotesView context="home" />

    <!-- 删除项目确认弹窗 -->
    <n-modal
      v-model:show="showRemoveConfirm"
      preset="dialog"
      :title="t('home.removeTitle')"
      type="warning"
      :mask-closable="false"
      :positive-text="t('home.confirmRemove')"
      :negative-text="t('common.cancel')"
      @positive-click="confirmRemoveProject"
    >
      <div class="remove-confirm-body">
        {{ t('home.removeConfirmPrefix') }}
        <span class="remove-confirm-name">{{ removeProjectName }}</span>
        {{ t('home.removeConfirmSuffix') }}
      </div>
      <!-- 级联会话知会（P-20261003-145）：有会话才追加；有运行中的升级红色警示 -->
      <div
        v-if="removeSessionTotal > 0"
        data-testid="remove-session-impact"
        class="remove-session-impact"
        :class="{ 'remove-session-impact-running': removeSessionRunning > 0 }"
      >
        <NIcon
          v-if="removeSessionRunning > 0"
          class="remove-session-impact-icon"
          :size="14"
        >
          <WarningOutline />
        </NIcon>
        <span>{{ t('home.removeSessionsTotal', { count: removeSessionTotal }) }}</span>
        <span v-if="removeSessionRunning > 0">{{ t('home.removeSessionsRunning', { count: removeSessionRunning }) }}</span>
      </div>
      <!-- 驻留智能体会话知会（P-20261006-36）：免项目绑定但工作目录在项目内的
           agent 会话，默认随删除保留；文案与终端会话区分、不带运行态（agent
           会话几乎恒运行，报运行态是噪音） -->
      <div
        v-if="removeResidentAgents > 0"
        data-testid="remove-resident-agents"
        class="remove-session-impact"
      >
        <span>{{ t('home.removeResidentAgents', { count: removeResidentAgents }) }}</span>
      </div>
      <!-- 级联处置选项（P-20261006-36）：默认不勾（保守保留，agent 可能正收尾） -->
      <n-checkbox
        v-if="removeResidentAgents > 0"
        v-model:checked="closeResidentAgents"
        data-testid="remove-close-resident-agents"
        class="remove-close-resident"
      >
        {{ t('home.removeCloseResidentAgents') }}
      </n-checkbox>
    </n-modal>

    <!-- 项目卡右键菜单 -->
    <NDropdown
      v-model:show="cardContextShow"
      placement="bottom-start"
      trigger="manual"
      :x="cardContextX"
      :y="cardContextY"
      :options="cardContextOptions"
      @select="handleCardContextSelect"
      @clickoutside="cardContextShow = false"
    />

    <!-- 重新定位项目弹窗（失效恢复：ID/名称不变仅换路径，uiState/终端历史全保留；
         路径浏览与添加项目同款 PathInput） -->
    <n-modal
      v-model:show="showRelocateModal"
      preset="dialog"
      class="workspace-form-dialog"
      :show-icon="false"
      :title="t('home.relocateTitle')"
      :positive-text="t('common.confirm')"
      :negative-text="t('common.cancel')"
      :positive-button-props="{ loading: relocating }"
      :mask-closable="false"
      style="width: var(--modal-w-md); max-width: 94vw"
      @positive-click="confirmRelocateProject(fetchAllAheadBehind)"
    >
      <div class="relocate-body">
        <div class="relocate-hint">
          {{ t('home.relocateHint') }}
        </div>
        <div class="relocate-project-name">
          {{ relocateProjectName }}
        </div>
        <div class="relocate-field-label">
          {{ t('home.relocateNewPath') }}
        </div>
        <PathInput
          v-model:value="relocateNewPath"
          :input-label="t('home.relocateNewPath')"
          :disabled="relocating"
          :placeholder="t('home.pathPlaceholder')"
        />
      </div>
    </n-modal>

    <!-- 版本信息弹窗 -->
    <HomeVersionModal
      :show="showVersionModal && !!buildInfo"
      :build-info="buildInfo"
      @close="showVersionModal = false"
      @copy-commit="copyCommitId"
    />

    <!-- 设置弹窗（与项目页共享） -->
    <SettingsModal v-model:show="showSettingsModal" />

    <HelpCenter v-model:show="showHelpCenter" />
    <ShortcutsHelp v-model:show="showShortcutsHelp" />
  </div>
</template>

<style scoped>
.home-root {
  --home-inset: clamp(var(--space-3), 3vw, 56px);
  --home-width: 1680px;
  height: 100vh;
  height: 100dvh;
  background: color-mix(in srgb, var(--bg-panel) 75%, var(--bg-primary));
  display: flex;
  flex-direction: column;
}

/* 首页 dsh 控制台浮层：全屏覆盖（与远程控制台 overlay 同层级；
   自带工具条含刷新/新标签/关闭，Esc 亦可关） */
.dsh-console-home {
  position: fixed;
  inset: 0;
  z-index: 900;
}

.home-content {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}
.home-content.few-projects {
  --home-width: 1080px;
}

.remove-confirm-body { color: var(--text-body); font-size: 13px; }
.remove-confirm-name { color: var(--accent-red); font-weight: 500; }

/* 级联会话知会行（P-20261003-145）：默认中性提示；有运行中的升级红色警示 */
.remove-session-impact {
  display: flex;
  align-items: center;
  gap: 5px;
  margin-top: 8px;
  padding: 6px 10px;
  border-radius: 4px;
  background: var(--bg-surface);
  color: var(--text-secondary);
  font-size: 12px;
}
.remove-session-impact-running {
  background: color-mix(in srgb, var(--accent-red) 12%, transparent);
  color: var(--accent-red);
  font-weight: 500;
}
.remove-session-impact-icon { flex-shrink: 0; }

/* 驻留智能体会话处置选项（P-20261006-36）：知会行下的独立勾选行 */
.remove-close-resident {
  margin-top: 8px;
  font-size: 12px;
}

/* 重新定位弹窗 */
.relocate-body { display: flex; flex-direction: column; gap: 6px; }
.relocate-hint {
  font-size: 12px;
  color: var(--text-secondary);
  padding: 6px 10px;
  background: var(--bg-surface);
  border: 1px solid var(--border-default);
  border-radius: 6px;
  margin-bottom: 6px;
}
.relocate-field-label { font-size: 13px; color: var(--text-secondary); }
.relocate-project-name {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
  margin-bottom: 4px;
}
</style>
