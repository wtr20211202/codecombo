<script setup lang="ts">
import { ref } from 'vue'
import { NButton, NIcon } from 'naive-ui'
import {
  AddOutline,
  NotificationsOutline, SettingsOutline, ColorPaletteOutline,
  LockClosedOutline, ChatbubblesOutline, GlobeOutline, HelpCircleOutline, CloudCircleOutline,
  TvOutline, FlashOutline, DocumentTextOutline,
} from '@vicons/ionicons5'
import { useRouter } from 'vue-router'
import { useNotificationStore } from '../../stores/notification'
import { useThemeStore } from '../../stores/theme'
import { useLockStore } from '../../stores/lock'
import { themeRegistry } from '../../themes'
import { useI18n } from '../../composables/useI18n'
import { formatBadgeCount } from '../../utils/badge'
import { useAgentTerminal } from '../../composables/useAgentTerminal'
import { usePanelLayout } from '../../composables/usePanelLayout'
import InstanceSwitcher from '../../components/instance/InstanceSwitcher.vue'
import AppLogo from '../../components/common/AppLogo.vue'
import DshIcon from '../../components/common/DshIcon.vue'

const emit = defineEmits<{
  about: []
  add: []
  settings: []
  help: []
  shortcuts: []
}>()
const router = useRouter()
const { t } = useI18n()
const themeStore = useThemeStore()
const lockStore = useLockStore()
const notificationStore = useNotificationStore()
const panelLayout = usePanelLayout()
const agentTerminal = useAgentTerminal()
const showInstanceDetail = ref(false)

// 循环切换主题（与项目页 Layout 保持一致）
function cycleTheme() {
  const keys = Object.keys(themeRegistry) as Array<keyof typeof themeRegistry>
  if (keys.length === 0) return
  const idx = keys.indexOf(themeStore.currentTheme)
  themeStore.setTheme(keys[(idx + 1) % keys.length]!)
}

/** 首页笔记入口：近全屏 overlay，与远程控制台/agent docked overlay 交叉关闭
 *  （同为 z 900 全屏层；dsh 由 openNotesView 互斥收起）。笔记是项目无关的单库
 *  （P-20261108-3），首页与项目页两宿主同库同数据，无数据源可选 */
function openNotes() {
  panelLayout.showRemoteConsole.value = false
  agentTerminal.hideDocked()
  panelLayout.openNotesView()
}

// 同步中心快捷钮（P-20261023-1 入口三路之首页工具条）：同步中心是项目页侧栏
// 视图——首页先落项目页再置 sideView（panelLayout 是模块级单例，状态跨页保持）
function openSyncCenter() {
  panelLayout.sideView.value = 'sync'
  panelLayout.showSidePanel.value = true
  if (router.currentRoute.value.name !== 'project') router.push({ name: 'project' })
}

</script>

<template>
  <!-- 顶部标题栏 -->
  <header class="home-header">
    <div class="home-header-left">
      <InstanceSwitcher
        :show-detail="showInstanceDetail"
        @expand="showInstanceDetail = true"
        @collapse="showInstanceDetail = false"
      />
      <!-- 版本弹窗入口（P-20261107-1）：logo 即「关于与版本」位，title + pointer
           保可发现性；点击区随内容不随 flex 拉伸，空白头部不做意外热区 -->
      <button
        type="button"
        class="home-logo"
        :title="t('home.aboutVersion')"
        data-testid="home-logo"
        @click="emit('about')"
      >
        <AppLogo :size="32" />
        <span class="home-title">Codecombo</span>
        <span class="home-subtitle">{{ t('home.subtitle') }}</span>
      </button>
    </div>
    <!-- 首页工具条是目的地图标同屏面（P-20261022-2）：data-nav-surface 声明门禁
         完整性面——容器内 icon-only 按钮必须带 data-icon-nav 且与 NAV_ICONS 一致 -->
    <div
      class="home-header-actions"
      data-nav-surface="home-toolbar"
    >
      <!-- 值班大屏：独立全屏监控路由（第二块显示器/平板盯机群）。
           图标 TvOutline（盯屏/大屏）：原 SpeedometerOutline 与活动栏「仪表盘」
           面板一图两目的地（P-20261022-2 首批），仪表盘归还 Speedometer 专用 -->
      <button
        class="home-action-btn"
        :title="t('monitorBoard.title')"
        :aria-label="t('monitorBoard.title')"
        @click="router.push({ name: 'monitor' })"
      >
        <n-icon
          size="18"
          data-icon-nav="monitor"
        >
          <TvOutline />
        </n-icon>
      </button>
      <button
        class="home-action-btn"
        :title="t('agentTerminal.title')"
        :aria-label="t('agentTerminal.title')"
        @click="agentTerminal.open()"
      >
        <n-icon
          size="18"
          data-icon-nav="agent-terminal"
        >
          <!-- 与项目页活动栏注册表（panels/registry.ts）同源：终端会话管理=双对话气泡 -->
          <ChatbubblesOutline />
        </n-icon>
      </button>
      <button
        class="home-action-btn"
        :title="t('dshConsole.title')"
        :aria-label="t('dshConsole.title')"
        @click="panelLayout.showRemoteConsole.value = false; agentTerminal.hideDocked(); panelLayout.toggleDshConsole()"
      >
        <n-icon size="18">
          <DshIcon />
        </n-icon>
      </button>
      <button
        class="home-action-btn"
        :title="t('remoteConsole.title')"
        :aria-label="t('remoteConsole.title')"
        @click="panelLayout.showDshConsole.value = false; panelLayout.closeNotesView(); panelLayout.showRemoteConsole.value = true"
      >
        <n-icon
          size="18"
          data-icon-nav="remote-console"
        >
          <!-- 与项目页活动栏注册表（panels/registry.ts）同源：远程控制台=地球 -->
          <GlobeOutline />
        </n-icon>
      </button>
      <!-- 笔记独立视图（P-20261108-2）：notepad 式近全屏 overlay，可达性对齐远程控制台 -->
      <button
        class="home-action-btn"
        :title="t('notes.panel.title')"
        :aria-label="t('notes.panel.title')"
        data-testid="home-notes"
        @click="openNotes()"
      >
        <n-icon
          size="18"
          data-icon-nav="notes"
        >
          <!-- 与项目页活动栏注册表（panels/registry.ts）同源：笔记=文档 -->
          <DocumentTextOutline />
        </n-icon>
      </button>
      <button
        class="home-action-btn"
        :title="t('sync.title')"
        :aria-label="t('sync.title')"
        data-testid="home-sync-center"
        @click="openSyncCenter()"
      >
        <n-icon
          size="18"
          data-icon-nav="sync"
        >
          <!-- 与项目页活动栏注册表（panels/registry.ts）同源：多实例同步=云环 -->
          <CloudCircleOutline />
        </n-icon>
      </button>
      <button
        class="home-action-btn tools-start"
        :title="t('layout.settings')"
        :aria-label="t('layout.settings')"
        @click="emit('settings')"
      >
        <n-icon
          size="18"
          data-icon-nav="settings"
        >
          <SettingsOutline />
        </n-icon>
      </button>
      <button
        class="home-action-btn"
        :title="t('commandPalette.cmdToggleTheme')"
        :aria-label="t('commandPalette.cmdToggleTheme')"
        @click="cycleTheme"
      >
        <n-icon
          size="18"
          data-icon-nav="theme"
        >
          <ColorPaletteOutline />
        </n-icon>
      </button>
      <button
        class="home-action-btn"
        :title="t('notification.title')"
        :aria-label="t('notification.title')"
        @click="notificationStore.toggle()"
      >
        <n-icon
          size="18"
          data-icon-nav="notification-center"
        >
          <NotificationsOutline />
        </n-icon>
        <span
          v-if="notificationStore.unreadCount > 0"
          class="home-action-badge"
        >{{ formatBadgeCount(notificationStore.unreadCount) }}</span>
      </button>
      <button
        class="home-action-btn"
        :title="t('help.title')"
        :aria-label="t('help.title')"
        @click="emit('help')"
      >
        <n-icon
          size="18"
          data-icon-nav="help-center"
        >
          <HelpCircleOutline />
        </n-icon>
      </button>
      <button
        class="home-action-btn"
        :title="t('shortcuts.groupGlobal')"
        :aria-label="t('shortcuts.groupGlobal')"
        @click="emit('shortcuts')"
      >
        <n-icon
          size="18"
          data-icon-nav="shortcuts"
        >
          <!-- 图标 FlashOutline（闪电=快捷）：原与帮助中心共用 HelpCircle——两个
               相邻按钮同图零区分（P-20261022-2 首批） -->
          <FlashOutline />
        </n-icon>
      </button>
      <button
        class="home-action-btn"
        :title="t('layout.lock')"
        :aria-label="t('layout.lock')"
        @click="lockStore.lock()"
      >
        <n-icon
          size="18"
          data-icon-nav="lock"
        >
          <LockClosedOutline />
        </n-icon>
      </button>
      <n-button
        class="home-add-btn"
        type="primary"
        @click="emit('add')"
      >
        <template #icon>
          <n-icon data-icon-action="common.new">
            <AddOutline />
          </n-icon>
        </template>
        {{ t('home.addProject') }}
      </n-button>
    </div>
  </header>
</template>

<style scoped>
.home-header {
  flex: none;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2) var(--space-4);
  padding: var(--space-3) max(var(--home-inset), (100% - var(--home-width)) / 2 + var(--home-inset));
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-default);
}
.home-header-left,
.home-logo,
.home-header-actions {
  display: flex;
  align-items: center;
}
.home-header-left {
  min-width: 0;
  flex: 1 1 auto;
  gap: var(--space-3);
}
.home-logo {
  min-width: 0;
  gap: var(--space-2);
  border: 0;
  padding: 0;
  color: var(--text-primary);
  background: none;
  border-radius: var(--radius-md);
  cursor: pointer;
  white-space: nowrap;
}
.home-logo svg { flex: none; }
.home-title {
  font: var(--fw-semibold) 19px var(--font-display);
  letter-spacing: -0.5px;
}
.home-subtitle {
  overflow: hidden;
  text-overflow: ellipsis;
  border-left: 1px solid var(--border-default);
  padding-left: var(--space-3);
  margin-left: var(--space-1);
  font: var(--fw-regular) 12px var(--font-ui);
  color: var(--text-muted);
}
.home-header-actions {
  flex-wrap: wrap;
  justify-content: flex-end;
  margin-left: auto;
  gap: var(--space-1);
}
.home-action-btn {
  position: relative;
  display: inline-grid;
  place-items: center;
  width: 36px;
  height: max(34px, var(--hit-target-min));
  border: 0;
  border-radius: var(--radius-md);
  background: none;
  color: var(--text-body);
  cursor: pointer;
  transition: color var(--motion-fast), background-color var(--motion-fast);
}
.home-action-btn:is(:hover, :focus-visible) {
  background: var(--brand-accent-soft);
  color: var(--brand-accent);
}
.home-action-btn:active { background: var(--bg-active); }
.tools-start { margin-left: var(--space-4); }
.tools-start::before {
  content: '';
  position: absolute;
  left: -10px;
  width: 1px;
  height: 18px;
  background: var(--border-default);
}
.home-action-badge {
  position: absolute;
  top: -1px;
  right: -1px;
  min-width: 16px;
  padding-inline: var(--space-1);
  border-radius: 999px;
  background: var(--accent-red);
  color: var(--text-on-accent);
  font: var(--fw-semibold) 10px/16px var(--font-mono);
}
.home-add-btn { margin-left: var(--space-2); }

@media (min-width: 701px) and (max-width: 1024px) {
  .home-header { padding-inline: var(--space-4); }
  .home-header-actions { gap: 2px; }
  .home-action-btn {
    width: max(30px, var(--hit-target-min));
  }
}

/* 保留全部入口，窄屏整齐排成两行，添加项目占用第二行的空位。 */
@media (max-width: 700px) {
  .home-header { padding-block: var(--space-2); }
  .home-header-actions {
    display: grid;
    width: 100%;
    grid-template-columns: repeat(8, minmax(0, 1fr));
    gap: var(--space-1) 2px;
  }
  .home-action-btn { width: 100%; height: 40px; }
  .tools-start { margin: 0; }
  .tools-start::before { display: none; }
  .home-add-btn { grid-column: span 4; margin: 0; }
  .home-action-badge { right: 0; }
}
</style>
