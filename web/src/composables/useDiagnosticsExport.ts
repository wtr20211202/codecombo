// 诊断包导出流程（P-20261122-10 S2a；P-20261223-2 如实反馈）：从
// ServerLogsSection 抽出的 composable——导出是「probe 预览 + 双 POST 附带 +
// 状态排队 + 直链触发 + 结局轮询」的多步异步面，与日志窗口查看职责无关，
// 单独成件让分区组件保持查看器职责（组件 500 行纪律）。
//
// 直链不经 axios：429/409 的 JSON 只会变成浏览器下载条里的「网站出了问题」，
// 应用内无从感知——新后端先查导出状态端点排队（running/冷却 → 常驻等待），
// 触发直链后轮询 lastRun 如实提示成败；旧后端 404 降级现状（直链 + 「已开始」
// 提示，成败只在下载条），判定按实例缓存一次不再多跳（api 域内聚）。
import { computed, ref, type ComputedRef, type Ref } from 'vue'
import { useMessage } from 'naive-ui'
import { useI18n } from './useI18n'
import { formatBytes } from '../utils/bytes'
import { triggerDirectDownload } from '../utils/directDownload'
import { diagnosticsApi, fetchDiagnosticsExportStatus, type DiagnosticsExportStatus, type DiagnosticsProbe } from '../api/domains/diagnostics'
import {
  buildBrowserDiagnosticsPayload,
  buildServerClientReport,
  buildTerminalEventsReport,
} from '../utils/browserDiagnostics'

// 轮询节奏与硬上限（P-20261223-2 S4）：2s 一跳；上限 = 2×服务端预算 + 30s
//（预算随 deep 档 20s/30s）——轮询有硬上限，绝不无限转圈（旧后端闸卡死不殃及前端）
const DIAG_POLL_MS = 2000

function diagPollCapMs(deep: boolean): number {
  return 2 * (deep ? 30_000 : 20_000) + 30_000
}

function diagSleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

// errCode → i18n 键映射（服务端稳定分类标记；未知分类兜底通用失败文案）
const DIAG_FAILURE_KEYS: Record<string, string> = {
  plan_failed: 'monitor.serverLog.diagFailedPlan',
  write_failed: 'monitor.serverLog.diagFailedWrite',
  client_aborted: 'monitor.serverLog.diagFailedClient',
}

export function useDiagnosticsExport(): {
  diagProbe: Ref<DiagnosticsProbe | null>
  diagBusy: Ref<boolean>
  diagError: Ref<boolean>
  diagDeep: Ref<boolean>
  diagProgress: Ref<string>
  diagSizeText: ComputedRef<string>
  exportDiagnostics: () => Promise<void>
} {
  const { t } = useI18n()
  const message = useMessage()

  // ── 状态 ──
  const diagProbe = ref<DiagnosticsProbe | null>(null)
  const diagBusy = ref(false)
  const diagError = ref(false)
  // 深度诊断（P-20261124-1）：服务端预算 20s→30s + 追加宿主/TLS/网络/自连接取证
  const diagDeep = ref(false)
  // 常驻进度提示（排队/生成期间显示在动作行）：排队等待是分钟级过程，toast 会
  // 消失、按钮转圈不带数字——等待读数需要常驻位
  const diagProgress = ref('')

  const diagSizeText = computed(() => {
    const totals = diagProbe.value?.totals
    return totals ? formatBytes(totals.includedBytes) : ''
  })

  function diagFailureText(errCode: string, errMsg?: string): string {
    const base = t(DIAG_FAILURE_KEYS[errCode] ?? 'monitor.serverLog.diagFailedUnknown')
    return errMsg ? `${base} — ${errMsg}` : base
  }

  function triggerDiagDownload(deep: boolean, attachClient: boolean, attachTerm: boolean): void {
    triggerDirectDownload(
      diagnosticsApi.exportUrl({ days: 3, deep, clientReport: attachClient, terminalEvents: attachTerm }),
      'codecombo-diagnostics.zip',
    )
  }

  // ② 等待闸门空闲（running/冷却）：每 2s 轮询、常驻进度提示（已等待秒数/冷却
  // 倒计时）。返回等待结束后的最新状态快照（供 ④ 判「新于本次触发」的 lastRun）；
  // false = 硬上限到时仍未空闲——已弹红色超时提示，不再触发注定 409/429 的直链
  async function waitDiagGate(first: DiagnosticsExportStatus, deep: boolean): Promise<DiagnosticsExportStatus | false> {
    const cap = Date.now() + diagPollCapMs(deep)
    let st = first
    while (Date.now() < cap) {
      if (st.running) {
        diagProgress.value = t('monitor.serverLog.diagWaitingRunning', { n: Math.max(1, Math.round((st.elapsedMs || 0) / 1000)) })
        await diagSleep(DIAG_POLL_MS)
      } else if (st.cooldownRemainingMs > 0) {
        diagProgress.value = t('monitor.serverLog.diagWaitingCooldown', { n: Math.ceil(st.cooldownRemainingMs / 1000) })
        // 睡过冷却再复查（+250ms 防定时器早醒，醒后仍在冷却则下一轮续睡）
        await diagSleep(st.cooldownRemainingMs + 250)
      } else {
        diagProgress.value = ''
        return st
      }
      st = (await fetchDiagnosticsExportStatus()) ?? st
    }
    diagProgress.value = ''
    message.error(t('monitor.serverLog.diagWaitTimeout'))
    return false
  }

  // ④ 轮询导出结局：出现「新于触发前快照的已完结运行」（lastRun.startedAt 变化
  // 且 running=false）即本次导出的结局。判据用 startedAt 变化而非「startedAt ≥
  // 本地触发时刻」：远程实例/时钟漂移下跨机比时刻会误判成败，同一次 acquire 必然
  // 改写服务端 startedAt（快照对比无时钟假设）。到硬上限仍未见本次运行 → 中性
  // 提示（请求可能没送达服务端，成败看浏览器下载栏），不猜成败
  async function reportDiagOutcome(before: DiagnosticsExportStatus, deep: boolean): Promise<void> {
    const prevStartedAt = before.lastRun?.startedAt ?? ''
    const cap = Date.now() + diagPollCapMs(deep)
    let st = before
    while (Date.now() < cap) {
      diagProgress.value = st.running
        ? t('monitor.serverLog.diagExporting', { n: Math.max(1, Math.round((st.elapsedMs || 0) / 1000)) })
        : t('monitor.serverLog.diagExportStarting')
      await diagSleep(DIAG_POLL_MS)
      const next = await fetchDiagnosticsExportStatus()
      if (!next) continue
      if (!next.running && next.lastRun && next.lastRun.startedAt !== prevStartedAt) {
        diagProgress.value = ''
        if (next.lastRun.errCode) {
          // 失败提示按错误类别走 i18n（健壮性红线：英文错误串不直出 toast）——
          // 脱敏后的 errMsg 只作次要详情行缀在类别文案之后
          message.error(diagFailureText(next.lastRun.errCode, next.lastRun.errMsg))
          return
        }
        message.success(t('monitor.serverLog.diagDone', {
          size: formatBytes(next.lastRun.bytes),
          seconds: Math.max(1, Math.round(next.lastRun.durationMs / 1000)),
        }))
        return
      }
      st = next
    }
    diagProgress.value = ''
    message.warning(t('monitor.serverLog.diagOutcomeUnknown'))
  }

  async function exportDiagnosticsFlow(deep: boolean): Promise<void> {
    try {
      // 体量预览只是「先看多大」：失败不得阻断导出（P-20261124-1 S3④）——
      // 预览走 axios（可能超时/被拦截），导出是直链原生下载，两者失败面独立
      const res = await diagnosticsApi.probe({ days: 3, deep }, { silent: true })
      diagProbe.value = res.data ?? null
    } catch {
      diagProbe.value = null
      diagError.value = true // 仅表示「大小未知」，下载仍继续
    }
    // 浏览器快照自动附带（P-20261127-1）：点「导出诊断包」即视为同意——直链前
    // 恒先 POST 一份最新裁剪快照进服务端会话窗，成功才带 clientReport=1（点一次
    // B 拿全服务端+浏览器两面证据）；失败/超时直链退化纯服务端包（绝不阻断，
    // P-20261124-1 S3④ 纪律），参数不在场服务端不产生 browser.json 条目。
    // 恒发新快照不读「点过 A 没有」（lastReportPostAt 5min 前端窗口已退役）：
    // 环实时变、最新最有价值；服务端单 session ≤4 份滚动封顶天然兜底，前端无需
    // 去重。POST 只由本次显式点击触发，零自动后台申报（P-2b 隐私承诺不变）
    // 单次构造（P-20261126-2 B1 纪律）：client-report 与 terminal-events 两腿
    // 及其裁剪（各最新 50 条）共用同一份本地快照；本地 Blob（按钮 A）仍是
    // terminalEvents 80 条全量——口径差异（Blob 全量 vs POST 50 条）在构造处
    // 统一截断并注记（P-20261207-3）
    const payload = buildBrowserDiagnosticsPayload()
    let attachClient = false
    try {
      await diagnosticsApi.postClientReport(buildServerClientReport(payload), { timeout: 3000, silent: true })
      attachClient = true
    } catch {
      // 轻提示不阻断：直链随后照常触发（attachClient 保持 false=纯服务端包）
      message.warning(t('monitor.serverLog.diagClientReportFailed'))
    }
    // 终端事件取证腿（P-20261207-3）：串行于 client-report 之后——首个响应种下
    // 的 sc_diag_session cookie 在本请求自动携带，服务端复用同一 sid 不重铸；
    // 若并行发两请求会都无 cookie 各铸 sid，后发 Set-Cookie 覆盖打回另一腿关联。
    // 3s 超时 silent，失败轻提示不阻断；旧服务端 404 降级：terminalEvents 参数
    // 不带，导出照常（与 clientReport 两腿各自独立判态）
    let attachTerm = false
    try {
      await diagnosticsApi.postTerminalEvents(buildTerminalEventsReport(payload), { timeout: 3000, silent: true })
      attachTerm = true
    } catch {
      message.warning(t('monitor.serverLog.diagTerminalEventsFailed'))
    }
    // ① 先查状态（P-20261223-2 S4）：null = 旧后端（404）或探测失败 → 降级现状
    const gate = await fetchDiagnosticsExportStatus()
    if (gate === null) {
      triggerDiagDownload(deep, attachClient, attachTerm)
      message.success(
        diagProbe.value
          ? t('monitor.serverLog.diagStarted', { size: diagSizeText.value })
          : t('monitor.serverLog.diagStartedNoProbe'),
      )
      return
    }
    // ② 排队等待（running/冷却 → 常驻进度 + 硬上限），③ 触发直链，④ 轮询结局
    const ready = await waitDiagGate(gate, deep)
    if (!ready) return
    triggerDiagDownload(deep, attachClient, attachTerm)
    await reportDiagOutcome(ready, deep)
  }

  async function exportDiagnostics(): Promise<void> {
    // 单飞：排队/轮询期间按钮再点无效（naive-ui loading 不拦 click，本地闸兜底）
    if (diagBusy.value) return
    diagBusy.value = true
    diagError.value = false
    diagProgress.value = ''
    // finally 覆盖全流程收尾（排队/轮询是分钟级过程，任何一步失败都不得把按钮
    // 永久卡在 loading——原实现「触发即复位」的反面就是这里的整程复位）
    const deep = diagDeep.value
    try {
      await exportDiagnosticsFlow(deep)
    } finally {
      diagBusy.value = false
      diagProgress.value = ''
    }
  }

  return { diagProbe, diagBusy, diagError, diagDeep, diagProgress, diagSizeText, exportDiagnostics }
}
