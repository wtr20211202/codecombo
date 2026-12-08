<script setup lang="ts">
// 同步中心面板（P-20261023-1 方案③）布局壳（P-20261127-3 拆分后）：头部刷新 +
// 常驻方向指示器 + 接收端暂存终审 + 红线灰显 + 五子组件装配（配对卡/选择卡/
// 计划表/执行进度/定时折叠区）。状态与动作收敛在 composables/useSyncCenter，
// 经 provide 下发子组件（syncCenterKey）；子组件见 components/sync/。
import { provide, watch } from 'vue'
import {
  ArrowDownOutline, ArrowUpOutline, CloudDownloadOutline, CloudUploadOutline,
  RefreshOutline, WarningOutline,
} from '@vicons/ionicons5'
import { NButton, NIcon, NSpin, NTooltip } from 'naive-ui'
import { useI18n } from '../../composables/useI18n'
import { usePanelLayout } from '../../composables/usePanelLayout'
import { useSyncCenter, syncCenterKey } from '../../composables/useSyncCenter'
import SyncPairingCard from '../../components/sync/SyncPairingCard.vue'
import SyncProjectPicker from '../../components/sync/SyncProjectPicker.vue'
import SyncPlanTable from '../../components/sync/SyncPlanTable.vue'
import SyncJobProgress from '../../components/sync/SyncJobProgress.vue'
import SyncCronSection from '../../components/sync/SyncCronSection.vue'
// 跨节共享节框架类（.sync-section 族/.sync-empty/.sync-chip/.sync-resolve-btn）
// 全局注入一次；子组件不再重复引入
import '../../components/sync/sync-shared.css'

const { t } = useI18n()
const { showSidePanel } = usePanelLayout()
// 状态与动作收敛面：壳自用解构 + provide 下发五子组件（agentSidebarTreeShared
// 同款 provide/inject 模式，避免十余 props 中继）
const syncCenter = useSyncCenter()
provide(syncCenterKey, syncCenter)
const {
  direction, directionLabel,
  stagedRows, resolveStaged, loadCredState,
  loadProjects, loading,
  relTime,
} = syncCenter

// 重开即携密面保鲜：侧栏容器是 v-show（SidePanel.vue），关闭面板不卸载本组件；
// 暂存确认/配对变更可发生在通知卡/其他标签页（定时清单的同源刷新归 SyncCronSection）
watch(showSidePanel, (open) => {
  if (open) void loadCredState()
})
</script>

<template>
  <div
    class="sync-panel"
    data-testid="sync-panel"
  >
    <div class="sync-header">
      <span class="sync-title">{{ t('sync.title') }}</span>
      <NButton
        quaternary
        size="tiny"
        :title="t('common.refresh')"
        data-testid="sync-refresh"
        @click="loadProjects()"
      >
        <template #icon>
          <NIcon><RefreshOutline /></NIcon>
        </template>
      </NButton>
    </div>

    <NSpin :show="loading">
      <div class="sync-body">
        <!-- 方向指示器（常驻大指示器：拉/推切换即翻转，按钮文案带方向词） -->
        <div
          class="sync-direction"
          data-testid="sync-direction"
          :class="direction === 'pull' ? 'is-pull' : 'is-push'"
          role="group"
          :aria-label="t('sync.directionAria')"
        >
          <button
            class="sync-dir-btn"
            data-testid="sync-dir-push"
            :class="{ 'is-active': direction === 'push' }"
            @click="direction = 'push'"
          >
            <NIcon size="18">
              <CloudUploadOutline />
            </NIcon>
            <span>{{ t('sync.dirPush') }}</span>
          </button>
          <span class="sync-dir-mid">
            <NIcon size="16">
              <ArrowUpOutline v-if="direction === 'push'" />
              <ArrowDownOutline v-else />
            </NIcon>
            <span class="sync-dir-label">{{ directionLabel }}</span>
          </span>
          <button
            class="sync-dir-btn"
            data-testid="sync-dir-pull"
            :class="{ 'is-active': direction === 'pull' }"
            @click="direction = 'pull'"
          >
            <NIcon size="18">
              <CloudDownloadOutline />
            </NIcon>
            <span>{{ t('sync.dirPull') }}</span>
          </button>
        </div>

        <!-- 实例对选择器（配对状态卡：离线标灰/携密徽章，仪式链在 useSyncCenter） -->
        <SyncPairingCard />

        <!-- 项目卡片列表 + 上下文勾选/携带开关（选择卡） -->
        <SyncProjectPicker />

        <!-- 接收端暂存终审（首次接收未核对 → 10min 内人工确认/拒绝） -->
        <section
          v-if="stagedRows.length > 0"
          class="sync-section"
          data-testid="sync-cred-staged"
        >
          <h3 class="sync-section-title">
            {{ t('sync.credStagedTitle') }}
          </h3>
          <div
            v-for="row in stagedRows"
            :key="row.ticket"
            class="sync-cred-staged-row"
          >
            <div class="sync-cred-staged-main">
              <span class="sync-cred-staged-peer">{{ t('sync.credStagedFrom', { peer: row.peerName }) }}</span>
              <span class="sync-cred-staged-meta">{{ row.summary }} · {{ t('sync.credStagedExpires', { time: relTime(row.expiresAt) }) }}</span>
            </div>
            <span class="sync-cred-staged-actions">
              <NButton
                size="tiny"
                type="warning"
                @click="resolveStaged(row, true)"
              >
                {{ t('sync.credStagedAccept') }}
              </NButton>
              <NButton
                size="tiny"
                @click="resolveStaged(row, false)"
              >
                {{ t('sync.credStagedReject') }}
              </NButton>
            </span>
          </div>
        </section>

        <!-- 红线灰显（红线分层说明：自动永不携密，手动走加密通道） -->
        <div
          class="sync-redline"
          data-testid="sync-redline"
        >
          <NIcon size="13">
            <WarningOutline />
          </NIcon>
          <span>{{ t('sync.redlineNote') }}</span>
          <NTooltip
            trigger="hover"
            placement="top"
          >
            <template #trigger>
              <span class="sync-redline-more">{{ t('sync.redlineMore') }}</span>
            </template>
            {{ t('sync.redlineDetail') }}
          </NTooltip>
        </div>

        <!-- plan 预览（计划表：四态行 + 冲突批量三键裁决） -->
        <SyncPlanTable />

        <!-- 执行大按钮 + 进度体系（方向词按钮/总进度条/单元状态机/结果卡） -->
        <SyncJobProgress />

        <!-- 定时同步（折叠区：清单 + 新建；域自管） -->
        <SyncCronSection />
      </div>
    </NSpin>
  </div>
</template>

<style scoped>
/* 主题适配：全部走既有主题变量（--sc-* / color-mix），禁硬编码色 */
.sync-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
}
.sync-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 10px 4px;
}
.sync-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-primary);
}
.sync-body {
  flex: 1;
  overflow-y: auto;
  padding: 0 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.sync-direction {
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  gap: 6px;
  align-items: center;
  padding: 6px;
  border: 1px solid var(--border-default);
  border-radius: 8px;
  background: var(--bg-surface);
}
.sync-dir-btn {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  padding: 6px 4px;
  border: 1px solid transparent;
  border-radius: 6px;
  background: none;
  color: var(--text-secondary);
  cursor: pointer;
  font-size: 11px;
}
.sync-dir-btn.is-active {
  border-color: var(--brand-accent);
  color: var(--brand-accent);
  background: color-mix(in srgb, var(--brand-accent) 10%, transparent);
}
.sync-dir-mid {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 1px;
  color: var(--text-secondary);
}
.sync-dir-label {
  font-size: 10px;
  white-space: nowrap;
}
/* 手动携密面（P-20261024-3）：暂存卡——警示色系与红线一致（徽章在配对卡、
   开关在选择卡，各自 scoped 随迁） */
.sync-cred-staged-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 8px;
  border: 1px solid color-mix(in srgb, var(--accent-orange, #f0a020) 35%, transparent);
  border-radius: 6px;
  background: color-mix(in srgb, var(--accent-orange, #f0a020) 6%, transparent);
}
.sync-cred-staged-main {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
}
.sync-cred-staged-peer {
  font-size: 11px;
  font-weight: 600;
  color: var(--text-primary);
}
.sync-cred-staged-meta {
  font-size: 10px;
  color: var(--text-dim);
  word-break: break-all;
}
.sync-cred-staged-actions {
  display: flex;
  gap: 4px;
  flex-shrink: 0;
}
.sync-redline {
  display: flex;
  align-items: center;
  gap: 5px;
  padding: 5px 8px;
  border-radius: 6px;
  background: color-mix(in srgb, var(--accent-orange, #f0a020) 8%, transparent);
  color: var(--text-secondary);
  font-size: 11px;
}
.sync-redline-more {
  margin-left: auto;
  color: var(--brand-accent);
  cursor: help;
  white-space: nowrap;
}
</style>
