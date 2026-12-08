<script setup lang="ts">
// 执行与进度（P-20261127-3 自 SyncCenterPanel 原位搬移）：方向词大按钮 +
// 进度体系（总进度条 百分比/字节/速率/剩余时间 + 单元状态机 + 结果卡汇总）。
// 执行动作/进度快照消费（WS 广播 + 轮询兜底）在 composables/useSyncCenter。
// 「执行+进度」同域且两块在壳模板 DOM 序位相邻，以双根 fragment 整体搬移保序。
// 样式随迁：仅本块 face 的类；跨节共享类在 sync-shared.css，由宿主壳引入。
import { NIcon } from 'naive-ui'
import {
  CheckmarkCircleOutline, CloseCircleOutline, CloudDownloadOutline, CloudUploadOutline,
} from '@vicons/ionicons5'
import { useI18n } from '../../composables/useI18n'
import { useSyncCenterContext } from '../../composables/useSyncCenter'
import { formatBytes } from '../../utils/bytes'

const { t } = useI18n()
const {
  direction, selectedPeerIds, executing, execute, mainButtonLabel,
  job, progressPercent, speedText, etaText, runningUnit, resultSummary,
  unitStateLabel, unitStateClass,
} = useSyncCenterContext()
</script>

<template>
  <!-- 执行按钮（永远带方向词） -->
  <button
    class="sync-execute"
    :class="direction === 'pull' ? 'is-pull' : 'is-push'"
    :disabled="executing || selectedPeerIds.length === 0"
    data-testid="sync-execute"
    @click="execute()"
  >
    <NIcon size="16">
      <CloudDownloadOutline v-if="direction === 'pull'" />
      <CloudUploadOutline v-else />
    </NIcon>
    {{ mainButtonLabel }}
  </button>

  <!-- 进度体系（总进度条 + 单元状态机 + 结果卡） -->
  <section
    v-if="job"
    class="sync-progress"
    data-testid="sync-progress"
  >
    <div class="sync-progress-head">
      <span>{{ t('sync.progressTitle', { peer: job.peerName }) }}</span>
      <span
        v-if="job.outcome === 'running'"
        class="sync-progress-live"
      >{{ progressPercent }}%</span>
    </div>
    <div class="sync-progress-bar">
      <div
        class="sync-progress-fill"
        :style="{ width: progressPercent + '%' }"
      />
    </div>
    <div class="sync-progress-stats">
      <span>{{ formatBytes(job.sentBytes) }} / {{ formatBytes(job.totalBytes) }}</span>
      <span>{{ speedText }}</span>
      <span
        v-if="etaText"
      >{{ t('sync.etaPrefix') }}{{ etaText }}</span>
    </div>
    <div
      v-if="runningUnit"
      class="sync-progress-current"
    >
      {{ t('sync.currentFile', { name: runningUnit.current || runningUnit.name }) }}
    </div>
    <div
      v-if="job.outcome === 'running' && !runningUnit && progressPercent === 0"
      class="sync-progress-enumerating"
    >
      {{ t('sync.enumerating') }}
    </div>
    <ul class="sync-units">
      <li
        v-for="u in job.units"
        :key="u.key"
        class="sync-unit"
        :class="unitStateClass(u)"
      >
        <span class="sync-unit-state">{{ unitStateLabel(u) }}</span>
        <span class="sync-unit-name">{{ u.name || u.key }}</span>
        <span
          v-if="u.error"
          class="sync-unit-error"
          :title="u.error"
        >{{ u.error }}</span>
      </li>
    </ul>
    <div
      v-if="resultSummary && job.outcome !== 'running'"
      class="sync-result"
      data-testid="sync-result"
    >
      <NIcon
        size="14"
        :color="job.outcome === 'done' ? 'var(--accent-green)' : 'var(--accent-orange)'"
      >
        <CheckmarkCircleOutline v-if="job.outcome === 'done'" /><CloseCircleOutline v-else />
      </NIcon>
      <span>{{ t('sync.resultSummary', { done: resultSummary.done, failed: resultSummary.failed, skipped: resultSummary.skipped }) }}</span>
      <span class="sync-result-meta">{{ formatBytes(job.sentBytes) }} · {{ speedText }}</span>
    </div>
  </section>
</template>

<style scoped>
/* 主题适配：全部走既有主题变量（--sc-* / color-mix），禁硬编码色 */
.sync-execute {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 9px;
  border: none;
  border-radius: 8px;
  font-size: 13px;
  font-weight: 600;
  /* 主色上的对比文字：主题「on-primary」语义变量（既有按钮面同源），不走字面色 */
  color: var(--text-on-accent, var(--bg-primary));
  background: var(--brand-accent);
  cursor: pointer;
}
.sync-execute.is-pull {
  background: var(--accent-blue, #2080f0);
}
.sync-execute:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.sync-progress {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 8px;
  border: 1px solid var(--border-default);
  border-radius: 8px;
}
.sync-progress-head {
  display: flex;
  justify-content: space-between;
  font-size: 11px;
  color: var(--text-secondary);
}
.sync-progress-live {
  color: var(--brand-accent);
  font-weight: 600;
}
.sync-progress-bar {
  height: 6px;
  border-radius: 3px;
  background: var(--bg-hover);
  overflow: hidden;
}
.sync-progress-fill {
  height: 100%;
  background: var(--brand-accent);
  /* 进度条 width 跟手（功能性：与传输字节节奏同步，VersionPanel 进度条同款豁免语义） */
  transition: width var(--motion-base) ease;
}
.sync-progress-stats {
  display: flex;
  gap: 12px;
  font-size: 10px;
  color: var(--text-muted);
}
.sync-progress-current,
.sync-progress-enumerating {
  font-size: 11px;
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sync-units {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 140px;
  overflow-y: auto;
}
.sync-unit {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
}
.sync-unit-state {
  flex-shrink: 0;
  color: var(--text-muted);
}
.sync-unit.is-done .sync-unit-state { color: var(--accent-green, #18a058); }
.sync-unit.is-failed .sync-unit-state { color: var(--accent-red, #d03050); }
.sync-unit.is-conflict .sync-unit-state { color: var(--accent-orange, #f0a020); }
.sync-unit.is-active .sync-unit-state { color: var(--brand-accent); }
.sync-unit-name {
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sync-unit-error {
  margin-left: auto;
  max-width: 45%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--accent-red, #d03050);
  font-size: 10px;
}
.sync-result {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  color: var(--text-secondary);
}
.sync-result-meta {
  margin-left: auto;
  color: var(--text-muted);
}
</style>
