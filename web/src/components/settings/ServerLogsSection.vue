<script setup lang="ts">
// 服务日志分区（P-20261008-15）：本机服务自身运行日志（DataDir/logs/ 按日滚动
// 文件）的应用内只读查看面——服务异常免登机 tail，手机/远程无 SSH 形态的排障
// 入口。日期下拉 + 尾部窗口 + 关键词过滤（服务端 q 过滤防前端拉全量）+ 刷新 +
// 复制/交给智能体（错误日志面板同族惯例：日志尾部贴给 agent 会话诊断服务问题，
// 装箱由 useAgentFix 的 fitByBytes/任务文件降级链既有承担）。
// 敏感面：服务端读侧默认遮蔽（token/口令赋值/云密钥→***，响应 masked 回显）；
// 过滤防抖 400ms——搜索框每键入一击触发一次窗口请求，防抖压成末值一发。
//
// 诊断包导出（P-20261122-10 S2a）：本分区是「排障」场景的自然落点——
// 窗口只能看尾部几百行，跨模块/跨天/更新链/平台信息要看全量就得打整包。
// 交互流程（P-20261223-2 起含状态排队与结局轮询）整体在
// composables/useDiagnosticsExport——本组件只承载模板绑定与按钮 A
//（浏览器诊断，另一独立动作）。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { NButton, NCheckbox, NEmpty, NInput, NSelect, useMessage } from 'naive-ui'
import { CopyOutline, DownloadOutline, RefreshOutline, TerminalOutline } from '@vicons/ionicons5'
import { useI18n } from '../../composables/useI18n'
import { useAgentFix } from '../../composables/useAgentFix'
import { useDiagnosticsExport } from '../../composables/useDiagnosticsExport'
import { copyText } from '../../utils/clipboard'
import { formatBytes } from '../../utils/bytes'
import { formatDateTime } from '../../utils/git'
import { triggerDirectDownload } from '../../utils/directDownload'
import { serverLogApi, type ServerLogTail } from '../../api/domains/system'
import { diagnosticsApi, type AutoSnapshotListReport } from '../../api/domains/diagnostics'
import {
  buildBrowserDiagnosticsPayload,
  buildServerClientReport,
  downloadBrowserDiagnostics,
} from '../../utils/browserDiagnostics'

const { t } = useI18n()
const message = useMessage()
const { handToAgent } = useAgentFix()

// ── 状态 ──
const dates = ref<string[]>([])
const date = ref<string>('') // '' = 今日（服务端当日口径，与写侧滚动同域）
const query = ref('')
const tail = ref<ServerLogTail | null>(null)
const loading = ref(false)
const loadFailed = ref(false)

// 日期选项：顶部「今日」恒在（服务端缺省口径），其下为磁盘上的历史日期
const dateOptions = computed(() => [
  { label: t('monitor.serverLog.today'), value: '' },
  ...dates.value.map((d) => ({ label: d, value: d })),
])

const linesText = computed(() => (tail.value ? tail.value.lines.join('\n') : ''))
const hasContent = computed(() => !!tail.value && !tail.value.missing && tail.value.lines.length > 0)

// ── 拉取 ──
async function fetchTail(): Promise<void> {
  loading.value = true
  loadFailed.value = false
  try {
    const res = await serverLogApi.tail({ date: date.value || undefined, q: query.value.trim() || undefined })
    tail.value = res.data ?? null
  } catch {
    // 失败态就地呈现（axios 拦截器已弹全局 toast）；保旧数据避免闪空
    loadFailed.value = true
  } finally {
    loading.value = false
  }
}

async function fetchDates(): Promise<void> {
  try {
    const res = await serverLogApi.dates({ silent: true })
    dates.value = res.data ?? []
  } catch {
    // 清单失败降级为仅「今日」档（tail 仍可用）；不弹全局噪音
    dates.value = []
  }
}

// ── 自动快照状态（P-20261127-6 S4）──
// 最近采集时刻/份数/占用一行读数（读数失败整行降级缺席，不弹全局噪音）——
// 快照存档是周期落盘的崩溃前证据窗，这里只做可见性，采集节奏全在服务端
const autoSnap = ref<AutoSnapshotListReport | null>(null)

async function fetchAutoSnap(): Promise<void> {
  try {
    const res = await diagnosticsApi.autoSnapshots({ silent: true })
    autoSnap.value = res.data ?? null
  } catch {
    autoSnap.value = null
  }
}

const autoSnapText = computed(() => {
  const a = autoSnap.value
  if (!a) return ''
  if (a.count > 0 && a.latest) {
    return t('monitor.serverLog.autoSnapState', {
      time: formatDateTime(a.latest.generatedAt),
      n: a.count,
      size: formatBytes(a.totalBytes),
    })
  }
  if (a.intervalMin > 0) return t('monitor.serverLog.autoSnapEmpty', { min: a.intervalMin })
  return t('monitor.serverLog.autoSnapOff')
})

// 最新快照直链下载（同源原生 GET，服务端固定文件名）——存档在盘时才可点
function downloadLatestSnapshot(): void {
  const name = autoSnap.value?.latest?.file || 'codecombo-auto-snapshot.json'
  triggerDirectDownload(diagnosticsApi.latestAutoSnapshotUrl(), name)
}

function refresh(): void {
  void fetchTail()
  void fetchDates()
  void fetchAutoSnap()
}

// 搜索防抖 400ms：每键入一击都会触发一次窗口请求（服务端过滤），防抖压成末值
let debounceTimer: ReturnType<typeof setTimeout> | null = null
watch(query, () => {
  if (debounceTimer) clearTimeout(debounceTimer)
  debounceTimer = setTimeout(() => {
    debounceTimer = null
    void fetchTail()
  }, 400)
})
watch(date, () => void fetchTail())

onMounted(() => {
  void fetchDates()
  void fetchTail()
  void fetchAutoSnap()
})
onBeforeUnmount(() => {
  if (debounceTimer) clearTimeout(debounceTimer)
})

// ── 动作 ──
const copied = ref(false)
async function copyAll(): Promise<void> {
  const ok = await copyText(linesText.value)
  if (ok) {
    copied.value = true
    setTimeout(() => { copied.value = false }, 1500)
  } else {
    message.error(t('common.copyFailed'))
  }
}

// 交给智能体（错误日志面板 agent.fix 同族，专用 serverLog 上下文）：日志尾部
// 作为诊断详情发起修复会话——敏感值确认/装箱/任务文件降级/免项目发起全走
// handToAgent 既有链（诊断对象是服务进程，无项目上下文也可发起）
function fixWithAgent(): void {
  void handToAgent({
    kind: 'serverLog',
    date: tail.value?.date || date.value || '',
    detail: linesText.value,
  })
}

// ── 诊断包导出（P-20261122-10；P-20261223-2 如实反馈）──
// 流程整体在 composables/useDiagnosticsExport（probe 预览 + 双 POST 附带 +
// 状态排队 + 直链触发 + 结局轮询），组件只解构绑定面；深度档复选框/体量注记/
// 常驻进度读数都由 composable 的状态直接承载
const {
  diagProbe, diagBusy, diagError, diagDeep, diagProgress,
  diagSizeText, exportDiagnostics,
} = useDiagnosticsExport()

// 浏览器诊断（P-20261124-2 S1a⑤，与上方服务端诊断包是两个独立动作）：
// 本地内存环（失败请求/未捕获异常/WS 关闭码/资源失败）立即生成 JSON 下载，
// Blob 不经服务器——服务器卡死/无法导出时仍可用；失败就地 toast 可重试
function exportBrowserDiagnostics(): void {
  let payload
  try {
    // 单次构造（P-20261126-2 B1）：本地下载与 POST 上传共用同一快照——环在变，
    // 两次构造可能不同，zip 内 browser.json 必须与用户本地文件一致
    payload = buildBrowserDiagnosticsPayload()
    const res = downloadBrowserDiagnostics(payload)
    message.success(t('monitor.serverLog.browserDiagDone', { n: res.entries }))
  } catch {
    message.error(t('monitor.serverLog.browserDiagFailed'))
    return
  }
  // 本地下载保底成功后才异步附带上传（P-20261126-2 P-2b）：server 作用域裁剪
  // 版（最新 50 条/无 resource/无 UA）进服务端 5 分钟会话窗；3s 超时 + silent，
  // 失败只提示「本地已保存」绝不阻断已完成的下载。P-20261127-1 后导出直链不再
  // 依赖此 POST（点「导出诊断包」会恒发自带新快照），此处保留 A 自身行为不变
  // ——显式点击触发的上报，点一次 A 服务端即留一份会话窗证据
  void (async () => {
    try {
      await diagnosticsApi.postClientReport(buildServerClientReport(payload), { timeout: 3000, silent: true })
    } catch {
      message.warning(t('monitor.serverLog.browserDiagNotAttached'))
    }
  })()
}
</script>

<template>
  <div
    class="svclog"
    data-testid="svclog"
  >
    <!-- 工具行：日期档 + 关键词过滤 + 刷新 -->
    <div class="svclog-toolbar">
      <NSelect
        v-model:value="date"
        size="tiny"
        :options="dateOptions"
        class="svclog-date"
        :aria-label="t('monitor.serverLog.dateLabel')"
        data-testid="svclog-date"
      />
      <NInput
        v-model:value="query"
        size="tiny"
        clearable
        :placeholder="t('monitor.serverLog.searchPlaceholder')"
        :aria-label="t('monitor.serverLog.searchPlaceholder')"
        class="svclog-search"
        data-testid="svclog-search"
      />
      <NButton
        size="tiny"
        quaternary
        :loading="loading"
        :aria-label="t('monitor.refresh')"
        data-testid="svclog-refresh"
        @click="refresh"
      >
        <template #icon>
          <RefreshOutline />
        </template>
        {{ t('monitor.refresh') }}
      </NButton>
    </div>

    <!-- 窗口状态注记：截尾/遮蔽/缺失/失败，一眼读出窗口口径 -->
    <div
      v-if="tail && !loadFailed"
      class="svclog-meta"
      data-testid="svclog-meta"
    >
      <span
        v-if="tail.truncated"
        class="svclog-chip svclog-chip-warn"
        data-testid="svclog-truncated"
      >{{ t('monitor.serverLog.truncated') }}</span>
      <span
        v-if="tail.masked"
        class="svclog-chip"
        :title="t('monitor.serverLog.maskedTip')"
        data-testid="svclog-masked"
      >{{ t('monitor.serverLog.masked') }}</span>
      <span class="svclog-count">{{ t('monitor.serverLog.lineCount', { n: tail.missing ? 0 : tail.lines.length }) }}</span>
    </div>

    <!-- 日志体：等宽终端样式（错误日志面板 console 色同族），单 pre 承载
         （≤1000 行整段渲染，无逐行组件树） -->
    <div
      class="svclog-body"
      data-testid="svclog-body"
    >
      <div
        v-if="loadFailed"
        class="svclog-empty"
      >
        <NEmpty :description="t('monitor.serverLog.loadFailed')" />
      </div>
      <div
        v-else-if="!tail"
        class="svclog-empty"
      >
        <NEmpty :description="t('monitor.serverLog.loading')" />
      </div>
      <div
        v-else-if="tail.missing"
        class="svclog-empty"
        data-testid="svclog-missing"
      >
        <NEmpty :description="t('monitor.serverLog.missing')" />
      </div>
      <div
        v-else-if="!hasContent"
        class="svclog-empty"
        data-testid="svclog-nohit"
      >
        <NEmpty :description="query.trim() ? t('monitor.serverLog.noMatch') : t('monitor.serverLog.empty')" />
      </div>
      <pre
        v-else
        class="svclog-lines"
        data-testid="svclog-lines"
      >{{ linesText }}</pre>
    </div>

    <!-- 动作行：导出诊断包 / 复制 / 交给智能体 -->
    <div class="svclog-actions">
      <span
        v-if="diagProbe"
        class="svclog-count"
        data-testid="svclog-diag-size"
      >{{ t('monitor.serverLog.diagSize', { size: diagSizeText, files: diagProbe.totals.packedFiles }) }}</span>
      <span
        v-else-if="diagError"
        class="svclog-chip svclog-chip-warn"
        data-testid="svclog-diag-error"
      >{{ t('monitor.serverLog.diagPreviewFailed') }}</span>
      <!-- 导出排队/生成进度（P-20261223-2）：常驻读数——上一次导出已进行秒数/
           冷却倒计时/本次生成秒数，等待过程应用内可见（此前只有按钮转圈） -->
      <span
        v-if="diagProgress"
        class="svclog-count"
        data-testid="svclog-diag-progress"
      >{{ diagProgress }}</span>
      <!-- 深度诊断是参数开关不是动作：放在按钮组之外，窄屏时单独占一行、
           不与三枚动作按钮抢同一行宽（组内不拆散是既定约束——见下方
           svclog-action-buttons 注释） -->
      <NCheckbox
        v-model:checked="diagDeep"
        size="small"
        class="svclog-deep"
        :title="t('monitor.serverLog.diagDeepTip')"
        data-testid="svclog-diag-deep"
      >
        {{ t('monitor.serverLog.diagDeep') }}
      </NCheckbox>
      <!-- 动作按钮成组：窄屏下整组换行（注记一行 / 按钮一行），不出现
           「注记 + 两按钮挤一行、第三枚单独掉行」的碎排 -->
      <div class="svclog-action-buttons">
        <NButton
          size="tiny"
          quaternary
          :title="t('monitor.serverLog.browserDiagTip')"
          data-testid="svclog-browser-diag"
          @click="exportBrowserDiagnostics"
        >
          <template #icon>
            <DownloadOutline />
          </template>
          {{ t('monitor.serverLog.browserDiagExport') }}
        </NButton>
        <NButton
          size="tiny"
          quaternary
          :loading="diagBusy"
          :title="t('monitor.serverLog.diagTip')"
          data-testid="svclog-diag"
          @click="exportDiagnostics"
        >
          <template #icon>
            <DownloadOutline />
          </template>
          {{ t('monitor.serverLog.diagExport') }}
        </NButton>
        <NButton
          size="tiny"
          quaternary
          :disabled="!hasContent"
          data-testid="svclog-copy"
          @click="copyAll"
        >
          <template #icon>
            <CopyOutline />
          </template>
          {{ copied ? t('console.errorCopied') : t('console.errorCopyRaw') }}
        </NButton>
        <NButton
          size="tiny"
          quaternary
          :disabled="!hasContent"
          :title="t('agent.fix.actionTitle')"
          data-testid="svclog-agent"
          @click="fixWithAgent"
        >
          <template #icon>
            <TerminalOutline />
          </template>
          {{ t('agent.fix.action') }}
        </NButton>
      </div>
    </div>

    <!-- 自动快照状态行（P-20261127-6）：最近采集时刻/份数/占用一行读数 +
         最新快照直链；title 写明落盘路径与内容域（「包留在用户机器」信任域，
         设置页声明面）。损坏计数用警示 chip 浮出（坏文件不是静默消失） -->
    <div
      class="svclog-autosnap"
      data-testid="svclog-autosnap"
    >
      <span
        v-if="autoSnapText"
        class="svclog-count"
        :title="t('monitor.serverLog.autoSnapTip')"
        data-testid="svclog-autosnap-state"
      >{{ autoSnapText }}</span>
      <span
        v-if="autoSnap && autoSnap.corrupt > 0"
        class="svclog-chip svclog-chip-warn"
        data-testid="svclog-autosnap-corrupt"
      >{{ t('monitor.serverLog.autoSnapCorrupt', { n: autoSnap.corrupt }) }}</span>
      <NButton
        v-if="autoSnap && autoSnap.count > 0"
        size="tiny"
        quaternary
        :title="t('monitor.serverLog.autoSnapTip')"
        data-testid="svclog-autosnap-download"
        @click="downloadLatestSnapshot"
      >
        <template #icon>
          <DownloadOutline />
        </template>
        {{ t('monitor.serverLog.autoSnapDownload') }}
      </NButton>
    </div>

    <p class="svclog-footnote">
      {{ t('monitor.serverLog.footnote') }}
    </p>
  </div>
</template>

<style scoped>
.svclog { display: flex; flex-direction: column; gap: var(--space-2); }
.svclog-toolbar { display: flex; align-items: center; gap: var(--space-2); }
.svclog-date { width: 170px; flex-shrink: 0; }
.svclog-search { flex: 1; min-width: 0; }
.svclog-meta { display: flex; align-items: center; gap: var(--space-2); flex-wrap: wrap; }
.svclog-chip {
  font-size: var(--fs-meta-min, 11.5px);
  padding: 1px 6px;
  border-radius: 2px;
  color: var(--accent-blue-light);
  background: color-mix(in srgb, var(--accent-blue-light) 10%, transparent);
}
.svclog-chip-warn { color: var(--accent-yellow-warm); background: color-mix(in srgb, var(--accent-yellow-warm) 12%, transparent); }
.svclog-count { font-size: var(--fs-meta-min, 11.5px); color: var(--text-dim); }
.svclog-body {
  background: var(--bg-primary);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-lg);
  min-height: 180px;
  max-height: 420px;
  overflow: auto;
}
.svclog-empty { display: flex; align-items: center; justify-content: center; min-height: 180px; }
.svclog-lines {
  margin: 0;
  padding: 8px var(--space-3);
  font-family: var(--font-mono, monospace);
  font-size: 11.5px;
  line-height: 1.55;
  color: var(--text-secondary);
  white-space: pre;
  word-break: normal;
  /* 长行（病态转储行被服务端截尾后仍可能很宽）横向滚动不撑破面板 */
  min-width: max-content;
}
/* 动作行允许换行（窄屏实测：体量注记 + 三枚按钮在 390px 下不换行会把
   注记挤成 18px 竖条、行高撑到 147px——flex 收缩反模式）；
   注记单行不折（它是状态读数，折行后不可读），退出到下一行由 wrap 承担 */
.svclog-actions { display: flex; align-items: center; justify-content: flex-end; gap: var(--space-2); flex-wrap: wrap; }
/* 体量提示贴左，动作按钮保持右下（提示是状态注记，不是按钮） */
.svclog-actions .svclog-count,
.svclog-actions .svclog-chip { margin-right: auto; white-space: nowrap; }
/* 三枚动作按钮成组换行：组内不拆散，窄屏整组落到注记下一行 */
.svclog-action-buttons { display: flex; align-items: center; gap: var(--space-2); flex-wrap: wrap; justify-content: flex-end; }
.svclog-deep {
  font-size: var(--fs-meta-min, 11.5px);
  color: var(--text-secondary);
  white-space: nowrap;
}
.svclog-footnote { margin: 0; font-size: var(--fs-meta-min, 11.5px); color: var(--text-dim); }
/* 自动快照状态行：读数贴左 + 下载按钮随后（窄屏换行由 wrap 承担，动作行同款） */
.svclog-autosnap { display: flex; align-items: center; gap: var(--space-2); flex-wrap: wrap; }
</style>
