<script setup lang="ts">
// 配对状态卡（P-20261127-3 自 SyncCenterPanel 原位搬移）：实例对选择器行
// （离线目标即时标灰禁用；push 多选）+ 携密就绪徽章（点击开配对管理对话框，
// 生成/录入/解除与首次核对仪式链在 composables/useSyncCenter）+ 上次携密元信息。
// 样式随迁：仅本卡 face 的类；跨节共享类（.sync-section 族/.sync-empty）在
// sync-shared.css，由宿主壳引入。
import { useI18n } from '../../composables/useI18n'
import { useSyncCenterContext } from '../../composables/useSyncCenter'

const { t } = useI18n()
const {
  direction, selectedPeerIds, togglePeer, remoteInstances,
  credReadyOf, credBadgeOf, openPairingDialog, pairingOf, relTime,
} = useSyncCenterContext()
</script>

<template>
  <!-- 实例对选择器（离线目标即时标灰禁用；push 多选） -->
  <section class="sync-section">
    <h3 class="sync-section-title">
      {{ t('sync.peerTitle') }}
    </h3>
    <div
      v-if="remoteInstances.length === 0"
      class="sync-empty"
    >
      {{ t('sync.noInstances') }}
    </div>
    <div
      v-else
      class="sync-peers"
      data-testid="sync-peers"
    >
      <label
        v-for="inst in remoteInstances"
        :key="inst.id"
        class="sync-peer"
        :class="{ 'is-offline': inst.status !== 'online', 'is-checked': selectedPeerIds.includes(inst.id) }"
      >
        <input
          type="checkbox"
          class="sync-peer-check"
          :disabled="inst.status !== 'online'"
          :checked="selectedPeerIds.includes(inst.id)"
          :aria-label="inst.name"
          @change="togglePeer(inst.id)"
        >
        <span class="sync-peer-name">{{ inst.name }}</span>
        <span
          class="sync-peer-status"
          :data-status="inst.status"
        >{{ t(`sync.peerStatus.${inst.status}`) }}</span>
        <button
          class="sync-chip sync-cred-badge"
          :class="{ 'is-on': credReadyOf(inst.id) }"
          data-testid="sync-cred-badge"
          :title="t('sync.credIncludeHint')"
          @click.prevent="openPairingDialog(inst.id)"
        >{{ credBadgeOf(inst.id) }}</button>
      </label>
      <div
        v-for="pid in selectedPeerIds"
        v-show="pairingOf(pid)?.lastCredSyncAt"
        :key="'cred-' + pid"
        class="sync-cred-meta"
      >
        <template v-if="pairingOf(pid)?.lastCredSyncAt">
          {{ t('sync.credLastSync', { time: relTime(pairingOf(pid)!.lastCredSyncAt), dir: pairingOf(pid)!.lastCredDirection === 'pull' ? t('sync.dirPull') : t('sync.dirPush') }) }}
        </template>
      </div>
    </div>
    <label class="sync-peer is-local">
      <span class="sync-peer-name">{{ t('sync.thisMachine') }}</span>
      <span
        class="sync-peer-status"
        data-status="local"
      >{{ direction === 'push' ? t('sync.srcSide') : t('sync.dstSide') }}</span>
    </label>
  </section>
</template>

<style scoped>
/* 主题适配：全部走既有主题变量（--sc-* / color-mix），禁硬编码色 */
.sync-peers {
  display: flex;
  flex-direction: column;
  gap: 3px;
  max-height: 180px;
  overflow-y: auto;
}
.sync-peer {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 3px 6px;
  border-radius: 5px;
  font-size: 12px;
  cursor: pointer;
}
.sync-peer:hover {
  background: color-mix(in srgb, var(--brand-accent) 6%, transparent);
}
.sync-peer.is-offline {
  opacity: 0.45;
  cursor: not-allowed;
}
.sync-peer.is-local {
  cursor: default;
  color: var(--text-muted);
}
.sync-peer-name {
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sync-peer-status {
  margin-left: auto;
  font-size: 10px;
  color: var(--text-muted);
}
.sync-peer-status[data-status='online'] {
  color: var(--accent-green, #18a058);
}
.sync-peer-status[data-status='offline'] {
  color: var(--text-muted);
}
/* 手动携密面（P-20261024-3）：配对徽章/携密开关/暂存卡——警示色系与红线一致 */
.sync-cred-badge {
  margin-left: auto;
  font-size: 10px;
  padding: 0 5px;
  cursor: pointer;
}
.sync-cred-badge.is-on {
  border-color: var(--accent-green);
  color: var(--accent-green);
}
.sync-cred-meta {
  font-size: 10px;
  color: var(--text-dim);
  padding-left: 22px;
}
</style>
