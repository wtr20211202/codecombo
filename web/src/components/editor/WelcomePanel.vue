<script setup lang="ts">
// 编辑器无打开文件时的欢迎页：Logo + 起步动作 + 最近文件 + 快捷键
import { computed } from 'vue'
import { useProjectStore } from '../../stores/project'
import { keycapParts, useKeymapStore, type KeymapAction } from '../../stores/keymap'
import { NIcon } from 'naive-ui'
import {
  AddOutline, SearchOutline, FolderOpenOutline,
  DocumentTextOutline, TimeOutline, CodeSlashOutline,
  SettingsOutline,
} from '@vicons/ionicons5'
import { useI18n } from '../../composables/useI18n'
import { useRecentFiles } from '../../composables/useRecentFiles'
import AppLogo from '../common/AppLogo.vue'

const emit = defineEmits<{
  (e: 'open-file', path: string): void
  (e: 'new-file'): void
  (e: 'open-command-palette'): void
  (e: 'open-project'): void
  (e: 'open-settings'): void
}>()

const { t } = useI18n()
const projectStore = useProjectStore()
const keymap = useKeymapStore()
const mod = typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/.test(navigator.platform || navigator.userAgent || '') ? '⌘' : 'Ctrl'
function keysFor(action: KeymapAction) {
  return keycapParts(keymap.combos[action]).map(key => key === 'Ctrl' ? mod : key)
}

// 最近文件记录/过滤逻辑在 useRecentFiles（模块级单例，记录不依赖本面板挂载）
const { currentProjectRecents } = useRecentFiles()

const startActions = computed(() => [
  { id: 'new', icon: AddOutline, label: t('commandPalette.cmdNewFile'), accent: true },
  { id: 'palette', icon: SearchOutline, keys: keysFor('commandPalette'), label: t('commandPalette.title') },
  { id: 'project', icon: FolderOpenOutline, label: t('home.addProject') },
  { id: 'settings', icon: SettingsOutline, keys: keysFor('openSettings'), label: t('layout.settings') },
])

const shortcuts = computed(() => [
  { keys: keysFor('quickOpen'), label: t('shortcuts.quickOpen') },
  { keys: keysFor('commandMode'), label: t('commandPalette.commandsMode') },
  { keys: keysFor('toggleSidebar'), label: t('shortcuts.toggleSidebar') },
  { keys: [mod, '1-9'], label: t('shortcuts.railPanels') },
  { keys: [mod, 'S'], label: t('layout.save') },
  { keys: ['Alt', '↑/↓'], label: t('layout.diffNav') },
])

function handleAction(id: string) {
  if (id === 'new') emit('new-file')
  else if (id === 'palette') emit('open-command-palette')
  else if (id === 'project') emit('open-project')
  else if (id === 'settings') emit('open-settings')
}
</script>

<template>
  <div class="welcome-root">
    <div class="welcome-brand">
      <AppLogo :size="48" />
      <div class="welcome-project">
        <h1
          class="welcome-title"
          :title="projectStore.currentProject?.name"
        >
          {{ projectStore.currentProject?.name || 'Codecombo' }}
        </h1>
        <div
          class="welcome-subtitle"
          :title="projectStore.currentProject?.path"
        >
          {{ projectStore.currentProject?.path || t('home.subtitle') }}
        </div>
      </div>
    </div>

    <div class="welcome-grid">
      <!-- 左侧：起步动作 -->
      <div class="welcome-card">
        <div class="card-header">
          <n-icon size="14">
            <CodeSlashOutline />
          </n-icon>
          <span>{{ t('layout.welcomeStart') }}</span>
        </div>
        <div class="action-grid">
          <button
            v-for="action in startActions"
            :key="action.id"
            class="action-item"
            :class="{ accent: action.accent }"
            @click="handleAction(action.id)"
          >
            <n-icon
              size="16"
              class="action-icon"
            >
              <component :is="action.icon" />
            </n-icon>
            <span class="action-label">{{ action.label }}</span>
            <kbd
              v-if="action.keys"
              aria-hidden="true"
            >{{ action.keys.join(' ') }}</kbd>
          </button>
        </div>
      </div>

      <!-- 右侧：最近文件 -->
      <div class="welcome-card">
        <div class="card-header">
          <n-icon size="14">
            <TimeOutline />
          </n-icon>
          <span>{{ t('layout.welcomeRecent') }}</span>
        </div>
        <div
          v-if="currentProjectRecents.length === 0"
          class="card-empty"
        >
          <n-icon size="26">
            <DocumentTextOutline />
          </n-icon>
          <span>{{ t('layout.welcomeNoRecent') }}</span>
          <button
            class="find-file"
            @click="emit('open-command-palette')"
          >
            {{ t('shortcuts.quickOpen') }}
          </button>
        </div>
        <div
          v-else
          class="recent-list"
        >
          <button
            v-for="rec in currentProjectRecents"
            :key="rec.path"
            class="recent-item"
            :title="rec.path"
            @click="emit('open-file', rec.path)"
          >
            <n-icon
              size="13"
              class="recent-icon"
            >
              <DocumentTextOutline />
            </n-icon>
            <div class="recent-main">
              <div class="recent-name">
                {{ rec.name }}
              </div>
              <div class="recent-path">
                {{ rec.path }}
              </div>
            </div>
          </button>
        </div>
      </div>
    </div>

    <!-- 底部：快捷键卡片 -->
    <div class="welcome-shortcuts">
      <div
        v-for="sc in shortcuts"
        :key="sc.label"
        class="shortcut-item"
      >
        <div class="shortcut-keys">
          <kbd
            v-for="k in sc.keys"
            :key="k"
          >{{ k }}</kbd>
        </div>
        <div class="shortcut-label">
          {{ sc.label }}
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 按实际编辑区宽度换列。高度不足时自动外边距归零，首项始终能滚到。 */
.welcome-root {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  overflow-y: auto;
  container-type: inline-size;
  padding: clamp(var(--space-3), 4%, 48px);
  gap: 24px;
}
.welcome-root > * {
  flex: none;
  width: min(100%, 760px);
}
.welcome-brand {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-top: auto;
}
.welcome-brand svg { flex: none; }
.welcome-project { min-width: 0; }
.welcome-title, .welcome-subtitle, .recent-name, .recent-path {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.welcome-title {
  font: var(--fw-semibold) 24px/1.4 var(--font-display);
  letter-spacing: -0.4px;
  color: var(--text-primary);
}
.welcome-subtitle, .recent-path {
  margin-top: 2px;
  font: 12px/1.5 var(--font-mono);
  color: var(--text-muted);
}
.welcome-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 24px;
}
.welcome-card {
  display: flex;
  flex-direction: column;
  min-width: 0;
  gap: var(--space-3);
}
.card-header {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--text-body);
  font: var(--fw-semibold) 14px/1.5 var(--font-ui);
}
.card-header .n-icon { color: var(--brand-accent); }
.action-grid, .recent-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.action-item, .recent-item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  border: 1px solid transparent;
  background: transparent;
  color: var(--text-body);
  border-radius: var(--radius-md);
  padding: var(--space-2) var(--space-3);
  font: var(--fw-medium) 13px/1.5 var(--font-ui);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--motion-fast), color var(--motion-fast);
}
.action-item {
  min-height: 44px;
  flex-wrap: wrap;
  background: var(--bg-panel);
}
.action-label { margin-right: auto; }
.action-item.accent {
  background: var(--brand-accent-soft);
  color: var(--brand-accent);
}
.action-item:is(:hover, :focus-visible), .recent-item:is(:hover, :focus-visible) {
  color: var(--brand-accent);
  background: var(--brand-accent-soft);
  border-color: var(--brand-accent);
}
.recent-icon { color: var(--text-muted); }
.recent-main { min-width: 0; }
.recent-list {
  overflow-y: auto;
  max-height: 192px;
  padding: 2px;
}
.card-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  flex: 1;
  gap: var(--space-2);
  min-height: 142px;
  padding: var(--space-3);
  background: var(--bg-panel);
  border-radius: var(--radius-lg);
  color: var(--text-secondary);
  font-size: 13px;
  text-align: center;
}
.find-file {
  color: var(--brand-accent);
  background: transparent;
  font: inherit;
  border: none;
  cursor: pointer;
  min-height: var(--hit-target-min);
}
.find-file:hover { text-decoration: underline; }
.welcome-shortcuts {
  margin-bottom: auto;
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--space-3) 24px;
  border-top: 1px solid var(--border-default);
  padding-top: 20px;
}
.shortcut-item {
  display: flex;
  flex-direction: row-reverse;
  flex-wrap: wrap-reverse;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-1);
  color: var(--text-secondary);
  font-size: 12px;
}
.shortcut-keys { display: flex; gap: 3px; }
kbd {
  color: var(--text-secondary);
  background: var(--bg-primary);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-sm);
  padding: 1px 5px;
  font: var(--fw-medium) 11px/1.6 var(--font-mono);
}
@container (max-width: 580px) {
  .welcome-grid, .welcome-shortcuts { grid-template-columns: minmax(0, 1fr); }
  .welcome-grid { gap: var(--space-4); }
  .welcome-title { font-size: 20px; }
}
</style>
