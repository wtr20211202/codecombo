<script setup lang="ts">
// 定时同步折叠区（P-20261127-3 自 SyncCenterPanel 原位搬移，方案⑤：清单 +
// 新建对话框；调度执行在服务端分钟巡检）。定时域自管：清单加载/启停/删除/
// 立即执行/新建对话框都在本组件；新建沿用手头选择面（方向/对端/项目/上下文
// /忽略规则）经 useSyncCenterContext 只读取值。
// 重开即刷新：侧栏容器是 v-show（SidePanel.vue），关闭面板不卸载本组件
// ——onMounted 的 loadCrons 只在首次挂载跑一次，关→开不会重挂。定时任务可经
// API/其他标签页/试跑链变更，重开面板时重拉一次保「所见即最新」。
import { h, onMounted, ref, watch } from 'vue'
import { TimeOutline } from '@vicons/ionicons5'
import { NButton, NIcon, useDialog, useMessage } from 'naive-ui'
import { useI18n } from '../../composables/useI18n'
import { usePanelLayout } from '../../composables/usePanelLayout'
import { useSyncCenterContext, DIALOG_INPUT_STYLE } from '../../composables/useSyncCenter'
import { syncApi } from '../../api/domains/sync'
import type { SyncCron } from '../../api/domains/sync'

const { t } = useI18n()
const message = useMessage()
const dialog = useDialog()
const { showSidePanel } = usePanelLayout()
// 新建对话框沿用手头选择面（只读；选择交互在选择卡/配对卡）
const {
  direction, remoteInstances, selectedPeerIds, selectedProjectKeys, selectedContexts, includeIgnored,
} = useSyncCenterContext()

const crons = ref<SyncCron[]>([])
const cronSectionOpen = ref(false)

async function loadCrons() {
  try {
    const res = await syncApi.crons()
    crons.value = res.data ?? []
  } catch { /* 读面失败静默（折叠区非关键数据） */ }
}

watch(showSidePanel, (open) => {
  if (open) void loadCrons()
})

function cronScheduleText(c: SyncCron): string {
  const hh = String(c.hour).padStart(2, '0')
  const mm = String(c.minute).padStart(2, '0')
  return t('sync.cronSchedule', { time: `${hh}:${mm}` })
}

async function toggleCron(c: SyncCron) {
  if (!c.id) return
  try {
    await syncApi.updateCron(c.id, { ...c, enabled: !c.enabled })
    await loadCrons()
  } catch {
    message.error(t('sync.startFailed'))
  }
}

async function deleteCron(c: SyncCron) {
  if (!c.id) return
  try {
    await syncApi.deleteCron(c.id)
    await loadCrons()
  } catch {
    message.error(t('sync.startFailed'))
  }
}

async function runCronNow(c: SyncCron) {
  if (!c.id) return
  try {
    await syncApi.runCron(c.id)
    message.success(t('sync.started'))
  } catch {
    message.error(t('sync.startFailed'))
  }
}

function openCronDialog() {
  const name = ref(t('sync.cronDefaultName'))
  const dir = ref<'pull' | 'push'>(direction.value)
  const hour = ref(3)
  const minute = ref(0)
  const policy = ref<'safe' | 'local-mirror' | 'peer-mirror'>('safe')
  const peers = () => remoteInstances.value.filter(i => i.status === 'online')
  const pickedPeers = ref<string[]>(selectedPeerIds.value.length ? [...selectedPeerIds.value] : [])
  const onlinePeers = peers()
  const firstPeer = onlinePeers[0]?.id
  if (pickedPeers.value.length === 0 && firstPeer) pickedPeers.value = [firstPeer]

  dialog.create({
    title: t('sync.cronNew'),
    content: () => h('div', { style: 'display:flex;flex-direction:column;gap:10px;font-size:12px;' }, [
      h('label', { style: 'display:flex;flex-direction:column;gap:4px;' }, [
        h('span', null, t('sync.cronNameField')),
        h('input', {
          value: name.value,
          onInput: (e: Event) => { name.value = (e.target as HTMLInputElement).value },
          style: DIALOG_INPUT_STYLE,
        }),
      ]),
      h('label', { style: 'display:flex;flex-direction:column;gap:4px;' }, [
        h('span', null, t('sync.deliverPeer')),
        h('select', {
          multiple: true,
          style: DIALOG_INPUT_STYLE + 'min-height:64px;',
          onChange: (e: Event) => {
            pickedPeers.value = [...(e.target as HTMLSelectElement).selectedOptions].map(o => o.value)
          },
        }, onlinePeers.map(i => h('option', { value: i.id, selected: pickedPeers.value.includes(i.id) }, i.name))),
      ]),
      h('div', { style: 'display:flex;gap:8px;' }, [
        h('label', { style: 'display:flex;flex-direction:column;gap:4px;flex:1;' }, [
          h('span', null, t('sync.cronDirection')),
          h('select', {
            value: dir.value,
            onChange: (e: Event) => { dir.value = (e.target as HTMLSelectElement).value as 'pull' | 'push' },
            style: DIALOG_INPUT_STYLE,
          }, [
            h('option', { value: 'push' }, t('sync.dirPush')),
            h('option', { value: 'pull' }, t('sync.dirPull')),
          ]),
        ]),
        h('label', { style: 'display:flex;flex-direction:column;gap:4px;width:90px;' }, [
          h('span', null, t('sync.cronTime')),
          h('input', {
            type: 'time',
            value: `${String(hour.value).padStart(2, '0')}:${String(minute.value).padStart(2, '0')}`,
            onInput: (e: Event) => {
              const v = (e.target as HTMLInputElement).value.split(':')
              hour.value = Number(v[0] ?? 3)
              minute.value = Number(v[1] ?? 0)
            },
            style: DIALOG_INPUT_STYLE,
          }),
        ]),
      ]),
      h('label', { style: 'display:flex;flex-direction:column;gap:4px;' }, [
        h('span', null, t('sync.cronPolicyLabel')),
        h('select', {
          value: policy.value,
          onChange: (e: Event) => { policy.value = (e.target as HTMLSelectElement).value as 'safe' | 'local-mirror' | 'peer-mirror' },
          style: DIALOG_INPUT_STYLE,
        }, ['safe', 'local-mirror', 'peer-mirror'].map(p =>
          h('option', { value: p }, t('sync.cronPolicy.' + p)),
        )),
      ]),
    ]),
    positiveText: t('sync.cronCreate'),
    negativeText: t('common.cancel'),
    onPositiveClick: async () => {
      if (pickedPeers.value.length === 0) {
        message.warning(t('sync.selectPeerFirst'))
        return false
      }
      try {
        await syncApi.createCron({
          name: name.value.trim() || t('sync.cronDefaultName'),
          direction: dir.value,
          peerIds: pickedPeers.value,
          projectKeys: [...selectedProjectKeys.value],
          contexts: [...selectedContexts.value],
          conflictPolicy: policy.value,
          includeIgnored: includeIgnored.value,
          hour: hour.value,
          minute: minute.value,
          enabled: true,
        })
        await loadCrons()
        message.success(t('sync.started'))
      } catch {
        message.error(t('sync.startFailed'))
        return false
      }
      return true
    },
  })
}

onMounted(() => {
  void loadCrons()
})
</script>

<template>
  <!-- 定时同步（折叠区：清单 + 新建；方案⑤） -->
  <section class="sync-section">
    <div class="sync-section-head">
      <button
        class="sync-cron-toggle"
        data-testid="sync-cron-toggle"
        @click="cronSectionOpen = !cronSectionOpen"
      >
        <NIcon size="13">
          <TimeOutline />
        </NIcon>
        {{ t('sync.cronTitle') }}
        <span
          v-if="crons.length"
          class="sync-count"
        >{{ crons.length }}</span>
      </button>
      <NButton
        v-if="cronSectionOpen"
        quaternary
        size="tiny"
        data-testid="sync-cron-new"
        @click="openCronDialog()"
      >
        {{ t('sync.cronNew') }}
      </NButton>
    </div>
    <div
      v-if="cronSectionOpen"
      class="sync-crons"
      data-testid="sync-crons"
    >
      <div
        v-for="c in crons"
        :key="c.id"
        class="sync-cron-row"
      >
        <span
          class="sync-cron-name"
          :title="c.lastNote || c.name"
        >{{ c.name }}</span>
        <span class="sync-cron-meta">{{ cronScheduleText(c) }}</span>
        <span
          class="sync-cron-policy"
          :title="t('sync.cronPolicy.' + (c.conflictPolicy || 'safe'))"
        >{{ t('sync.cronPolicy.' + (c.conflictPolicy || 'safe')) }}</span>
        <button
          class="sync-resolve-btn"
          :title="t('sync.cronRunNow')"
          @click="runCronNow(c)"
        >
          ▶
        </button>
        <button
          class="sync-resolve-btn"
          :class="{ 'is-off': !c.enabled }"
          :title="c.enabled ? t('sync.cronDisable') : t('sync.cronEnable')"
          @click="toggleCron(c)"
        >
          {{ c.enabled ? 'ON' : 'OFF' }}
        </button>
        <button
          class="sync-resolve-btn"
          :title="t('common.delete')"
          @click="deleteCron(c)"
        >
          ✕
        </button>
      </div>
      <div
        v-if="crons.length === 0"
        class="sync-empty"
      >
        {{ t('sync.cronEmpty') }}
      </div>
    </div>
  </section>
</template>

<style scoped>
/* 主题适配：全部走既有主题变量（--sc-* / color-mix），禁硬编码色。
   清单行（.sync-cron-row 族）与原文件一致无样式规则（裸块排布），不新增。 */
.sync-cron-toggle {
  display: flex;
  align-items: center;
  gap: 5px;
  padding: 4px 6px;
  border: none;
  border-radius: 5px;
  background: none;
  color: var(--text-secondary);
  font-size: 11px;
  cursor: pointer;
}
.sync-cron-toggle:hover {
  background: color-mix(in srgb, var(--brand-accent) 6%, transparent);
}
</style>
