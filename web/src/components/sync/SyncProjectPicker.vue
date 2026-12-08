<script setup lang="ts">
// 项目选择卡（P-20261127-3 自 SyncCenterPanel 原位搬移）：项目清单多选
// （全选/搜索/上次同步标记/重跑上次）+ 同步内容上下文勾选 chips + 携带开关
// （含红线项手动携密开关）——同属「选择要同步什么」连续面，两节在壳模板
// DOM 序位相邻，以双根 fragment 整体搬移保序。
// 样式随迁：仅本卡 face 的类；跨节共享类（.sync-section 族/.sync-empty/
// .sync-chip）在 sync-shared.css，由宿主壳引入。
import { NButton, NCheckbox, NIcon, NInput } from 'naive-ui'
import { RefreshOutline, TimeOutline } from '@vicons/ionicons5'
import { useI18n } from '../../composables/useI18n'
import { useSyncCenterContext } from '../../composables/useSyncCenter'

const { t } = useI18n()
const {
  projectCards, selectedProjectKeys, projectSearch, visibleProjects, allSelected, toggleAll,
  canRerunLast, rerunLast, relTime,
  selectedContexts, contextChips, globalChips, toggleContext, includeIgnored, includeGit, includeCredentials,
} = useSyncCenterContext()
</script>

<template>
  <!-- 项目卡片列表（多选/全选/搜索/上次同步/重跑上次） -->
  <section class="sync-section">
    <div class="sync-section-head">
      <h3 class="sync-section-title">
        {{ t('sync.projectsTitle') }}
        <span class="sync-count">{{ selectedProjectKeys.length }}/{{ projectCards.length }}</span>
      </h3>
      <NButton
        v-if="canRerunLast"
        quaternary
        size="tiny"
        data-testid="sync-rerun-last"
        @click="rerunLast()"
      >
        <template #icon>
          <NIcon><RefreshOutline /></NIcon>
        </template>
        {{ t('sync.rerunLast') }}
      </NButton>
    </div>
    <div class="sync-toolbar">
      <NInput
        v-model:value="projectSearch"
        size="small"
        :placeholder="t('sync.searchPlaceholder')"
        clearable
        data-testid="sync-search"
      />
      <NCheckbox
        :checked="allSelected"
        @update:checked="toggleAll()"
      >
        {{ t('sync.selectAll') }}
      </NCheckbox>
    </div>
    <div
      class="sync-projects"
      data-testid="sync-projects"
    >
      <label
        v-for="p in visibleProjects"
        :key="p.key"
        class="sync-project"
        :class="{ 'is-checked': selectedProjectKeys.includes(p.key) }"
      >
        <input
          v-model="selectedProjectKeys"
          type="checkbox"
          :value="p.key"
          :aria-label="p.name"
        >
        <span class="sync-project-main">
          <span class="sync-project-name">{{ p.name }}</span>
          <span
            v-if="p.lastSyncedAt"
            class="sync-project-meta"
            :title="t('sync.lastSync', { time: relTime(p.lastSyncedAt), dir: p.lastDirection === 'pull' ? t('sync.dirPull') : t('sync.dirPush') })"
          >
            <NIcon size="11"><TimeOutline /></NIcon>
            {{ relTime(p.lastSyncedAt) }}
            <span
              class="sync-behind-dot"
              :title="t('sync.behindHint')"
            />
          </span>
        </span>
      </label>
      <div
        v-if="visibleProjects.length === 0"
        class="sync-empty"
      >
        {{ t('sync.noProjects') }}
      </div>
    </div>
  </section>

  <!-- 上下文勾选 chips（默认定时任务；笔记单元 P-20261108-3 退役不再列出；全局组合默认关） -->
  <section class="sync-section">
    <h3 class="sync-section-title">
      {{ t('sync.contextTitle') }}
    </h3>
    <div class="sync-chips">
      <button
        v-for="chip in contextChips"
        :key="chip.kind"
        class="sync-chip"
        :class="{ 'is-on': selectedContexts.includes(chip.kind) }"
        :data-testid="`sync-ctx-${chip.kind}`"
        @click="selectedContexts = toggleContext(selectedContexts, chip.kind)"
      >
        {{ chip.label }}
      </button>
      <span class="sync-chip-divider" />
      <button
        v-for="chip in globalChips"
        :key="chip.kind"
        class="sync-chip"
        :class="{ 'is-on': selectedContexts.includes(chip.kind) }"
        :data-testid="`sync-ctx-${chip.kind}`"
        @click="selectedContexts = toggleContext(selectedContexts, chip.kind)"
      >
        {{ chip.label }}
      </button>
    </div>
    <div class="sync-switches">
      <NCheckbox
        :checked="includeIgnored"
        @update:checked="(v: boolean) => includeIgnored = v"
      >
        {{ t('sync.includeIgnored') }}
      </NCheckbox>
      <NCheckbox
        :checked="includeGit"
        @update:checked="(v: boolean) => includeGit = v"
      >
        {{ t('sync.includeGit') }}
      </NCheckbox>
    </div>
    <!-- 手动携密开关（P-20261024-3）：缺省关；勾选走确认+核对仪式，
         定时/自动路径服务端硬拒（红线分层） -->
    <div class="sync-switches sync-cred-switch">
      <NCheckbox
        :checked="includeCredentials"
        data-testid="sync-cred-include"
        @update:checked="(v: boolean) => includeCredentials = v"
      >
        <span
          class="sync-cred-label"
          :title="t('sync.credIncludeHint')"
        >{{ t('sync.credInclude') }}</span>
      </NCheckbox>
    </div>
  </section>
</template>

<style scoped>
/* 主题适配：全部走既有主题变量（--sc-* / color-mix），禁硬编码色 */
.sync-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
}
.sync-projects {
  display: flex;
  flex-direction: column;
  gap: 3px;
  max-height: 180px;
  overflow-y: auto;
}
.sync-project {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 3px 6px;
  border-radius: 5px;
  font-size: 12px;
  cursor: pointer;
}
.sync-project:hover {
  background: color-mix(in srgb, var(--brand-accent) 6%, transparent);
}
.sync-project-name {
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sync-project-main {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1;
}
.sync-project-meta {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  margin-left: auto;
  font-size: 10px;
  color: var(--text-muted);
  white-space: nowrap;
}
.sync-behind-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--accent-orange, #f0a020);
  display: none;
}
.sync-project-meta .sync-behind-dot {
  display: inline-block;
}
.sync-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  align-items: center;
}
.sync-chip-divider {
  width: 1px;
  height: 14px;
  background: var(--border-default);
}
.sync-switches {
  display: flex;
  gap: 14px;
  font-size: 12px;
}
/* 手动携密面（P-20261024-3）：携密开关——警示色系与红线一致 */
.sync-cred-switch {
  margin-top: 6px;
  padding-top: 6px;
  border-top: 1px dashed var(--border-default);
}
.sync-cred-label {
  color: var(--accent-orange, #f0a020);
  font-weight: 600;
}
</style>
