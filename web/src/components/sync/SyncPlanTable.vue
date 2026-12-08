<script setup lang="ts">
// 同步计划表（P-20261127-3 自 SyncCenterPanel 原位搬移）：plan 预览四态行 +
// 冲突批量三键裁决 + 逐项微调 + 退役单元显式成行（知情不执行）。
// 交互动作在 composables/useSyncCenter（resolveAll/resolveOne/setRowSelected）。
// 样式随迁：仅本表 face 的类；跨节共享类（.sync-section 族/.sync-resolve-btn）
// 在 sync-shared.css，由宿主壳引入。
import { NButton } from 'naive-ui'
import { useI18n } from '../../composables/useI18n'
import { useSyncCenterContext } from '../../composables/useSyncCenter'
import { formatBytes } from '../../utils/bytes'

const { t } = useI18n()
const {
  plan, conflictRows, actionRows, selectedRows,
  resolveAll, resolveOne, setRowSelected,
} = useSyncCenterContext()
</script>

<template>
  <!-- plan 预览（四态 + 冲突批量三键裁决） -->
  <section
    v-if="plan && plan.peerOnline && !plan.peerUnsupported"
    class="sync-section"
  >
    <div class="sync-section-head">
      <h3 class="sync-section-title">
        {{ t('sync.planTitle') }}
        <span
          v-if="plan.peerDiskInsufficient"
          class="sync-disk-warn"
        >{{ t('sync.diskInsufficient') }}</span>
      </h3>
      <span class="sync-plan-meta">{{ t('sync.planTotal', { n: selectedRows.length, size: formatBytes(plan.totalBytes) }) }}</span>
    </div>
    <div
      v-if="conflictRows.length > 0"
      class="sync-conflict-bar"
      data-testid="sync-conflict-bar"
    >
      <span>{{ t('sync.conflictCount', { n: conflictRows.length }) }}</span>
      <NButton
        size="tiny"
        @click="resolveAll('local')"
      >
        {{ t('sync.resolveAllLocal') }}
      </NButton>
      <NButton
        size="tiny"
        @click="resolveAll('peer')"
      >
        {{ t('sync.resolveAllPeer') }}
      </NButton>
      <NButton
        size="tiny"
        @click="resolveAll('skip')"
      >
        {{ t('sync.resolveAllSkip') }}
      </NButton>
    </div>
    <div
      class="sync-plan"
      data-testid="sync-plan"
    >
      <!-- retired 行（P-20261108-3）：旧对端仍带的笔记单元——显式成行标红、
           勾选禁用（知情不执行，不留静默半态） -->
      <label
        v-for="row in actionRows"
        :key="row.key"
        class="sync-plan-row"
        :class="{ 'is-conflict': row.state === 'conflict', 'is-retired': row.state === 'retired' }"
        :title="row.state === 'retired' ? t('sync.retiredHint') : undefined"
        :data-testid="row.state === 'retired' ? 'sync-plan-retired' : undefined"
      >
        <input
          type="checkbox"
          :checked="row.selected"
          :disabled="row.state === 'retired'"
          @change="setRowSelected(row, !row.selected)"
        >
        <span
          class="sync-plan-state"
          :data-state="row.state"
        >{{ t(`sync.state.${row.state}`) }}</span>
        <span class="sync-plan-name">{{ row.name }}</span>
        <span class="sync-plan-kind">{{ t(`sync.kind.${row.kind}`, row.kind) }}</span>
        <span class="sync-plan-size">{{ formatBytes(row.size) }}</span>
        <span
          v-if="row.state === 'conflict'"
          class="sync-plan-resolve"
        >
          <button
            class="sync-resolve-btn"
            :title="t('sync.resolveLocalHint')"
            @click.prevent="resolveOne(row, 'local')"
          >{{ t('sync.resolveLocal') }}</button>
          <button
            class="sync-resolve-btn"
            :title="t('sync.resolvePeerHint')"
            @click.prevent="resolveOne(row, 'peer')"
          >{{ t('sync.resolvePeer') }}</button>
          <button
            class="sync-resolve-btn"
            @click.prevent="resolveOne(row, 'skip')"
          >{{ t('sync.resolveSkip') }}</button>
        </span>
        <span
          v-if="row.gitBothChanged"
          class="sync-plan-gitwarn"
          :title="t('sync.gitBothHint')"
        >git</span>
      </label>
    </div>
  </section>
</template>

<style scoped>
/* 主题适配：全部走既有主题变量（--sc-* / color-mix），禁硬编码色 */
.sync-conflict-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  color: var(--accent-orange, #f0a020);
}
.sync-plan {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 200px;
  overflow-y: auto;
}
.sync-plan-row {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  padding: 3px 4px;
  border-radius: 4px;
}
.sync-plan-row.is-conflict {
  background: color-mix(in srgb, var(--accent-orange, #f0a020) 12%, transparent);
}
.sync-plan-state {
  flex-shrink: 0;
  padding: 0 5px;
  border-radius: 8px;
  font-size: 10px;
  color: var(--text-secondary);
  background: var(--bg-hover);
}
.sync-plan-state[data-state='conflict'] {
  color: var(--accent-orange, #f0a020);
}
.sync-plan-state[data-state='new'] {
  color: var(--brand-accent);
}
/* 退役单元（P-20261108-3）：对账红点——笔记不再随实例同步，行降透明度 + 状态红字 */
.sync-plan-row.is-retired {
  opacity: 0.75;
}
.sync-plan-state[data-state='retired'] {
  color: var(--accent-red);
}
.sync-plan-name {
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}
.sync-plan-kind {
  color: var(--text-muted);
  flex-shrink: 0;
}
.sync-plan-size {
  margin-left: auto;
  color: var(--text-muted);
  flex-shrink: 0;
}
.sync-plan-resolve {
  display: flex;
  gap: 3px;
  flex-shrink: 0;
}
.sync-plan-gitwarn {
  font-size: 10px;
  color: var(--accent-orange, #f0a020);
  flex-shrink: 0;
  cursor: help;
}
.sync-disk-warn {
  color: var(--accent-red, #d03050);
  font-weight: 400;
}
.sync-plan-meta {
  font-size: 11px;
  color: var(--text-muted);
}
</style>
