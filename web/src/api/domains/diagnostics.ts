// 诊断包导出 API（P-20261122-10 S2a）：一站式排障入口的浏览器侧契约。
//
// 为什么单开一个 domain 文件而不是塞进 system.ts：system.ts 已到 1139 行
// （冻结面，新增只会把「一次改动一个文件」变成合并冲突热点）；诊断包是
// 独立能力面（体量探针 + 直链下载），单文件单职责。
//
// 下载走同源直链而非 axios blob（utils/directDownload 的既定判词）：诊断包
// 正常几 MB、上限可到 64MiB——blob 反模式要把整包读进内存才触发保存，直链
// 把传输交还浏览器（原生进度条、流式落盘、失败可见）。
import type { AxiosRequestConfig } from 'axios'
import api from '../http'
import { instanceApiBase } from '../../utils/directDownload'
import type { ServerClientReportPayload, ServerTerminalEventsPayload } from '../../utils/browserDiagnostics'

/** manifest 条目状态（与 server/diagnostics 的 Status 常量一一对应） */
export type DiagnosticsEntryStatus = 'present' | 'truncated' | 'absent' | 'derived' | 'omitted' | 'denied'

export interface DiagnosticsFileEntry {
  /** zip 内条目名（logs/… / state/… / 顶层派生文件） */
  name: string
  /** 源路径（已归一为 $DATA_DIR / ~；派生文件无） */
  source?: string
  status: DiagnosticsEntryStatus
  originalBytes: number
  includedBytes: number
  omittedBytes?: number
  reason?: string
}

export interface DiagnosticsProbe {
  generatedAt: string
  version: string
  source: string
  mask: boolean
  logDays: number
  files: DiagnosticsFileEntry[]
  totals: {
    files: number
    packedFiles: number
    absent: number
    truncated: number
    omitted: number
    includedBytes: number
    /** 无压缩上界（真实 zip 因文本压缩远小于此） */
    zipUpperBoundBytes: number
  }
  limits: {
    fullFileBytes: number
    headBytes: number
    tailBytes: number
    rawBudgetBytes: number
    zipCapBytes: number
  }
  derivedFiles: string[]
  notes?: string[]
}

export interface DiagnosticsExportParams {
  /** 按日主日志天数（默认 3，服务端按 logRetentionDays 钳制） */
  days?: number
  /** 敏感值遮蔽，缺省开；false = 取证对账档（服务端 mask=0） */
  mask?: boolean
  /**
   * 深度诊断（P-20261124-1）：服务端预算 20s → 30s，追加 self-probe、
   * TLS 全窗扫描、dmesg 等 deep-only 探针（`?deep=1`）
   */
  deep?: boolean
  /**
   * 浏览器侧报告附带（P-20261126-2 S2 / P-20261127-1 修订）：点「导出诊断包」
   * 时前端**恒先**自动 POST 一份最新裁剪快照，POST 成功才置 true——失败/超时
   * 不带参数照常下载（纯服务端包，不阻断）。参数不在场服务端不产生
   * state/browser.json 条目（防 manifest 恒注 absent 稀释缺席证据语义）。
   * 经 /proxy 的远程实例 cookie Path 不匹配天然退化为 absent（fail-closed）
   */
  clientReport?: boolean
  /**
   * 终端事件取证附带（P-20261207-3）：与 clientReport 同族条件携带——前端
   * 「导出诊断包」同批双 POST（client-report → terminal-events 串行，后者
   * 复用前者种下的会话 cookie）成功才置 true。失败/超时/旧服务端 404 不带
   * 参数照常下载；参数不在场服务端不产生 state/terminal-events.json 条目。
   * 经 /proxy 的远程实例 cookie Path 不匹配天然退化为 absent（fail-closed）
   */
  terminalEvents?: boolean
  /**
   * 自动快照附带（P-20261127-6）：缺省附带（参数不带=开）；false 显式带
   * autoSnapshot=0 关闭——与周期设置 agentDiagAutoSnapshotMin 是两个控制面
   * （附带开关 × 采集周期，命名域统一 autoSnapshot 族）。盘上无快照/坏文件
   * 时 manifest 以 absent+reason 注明，绝不失败
   */
  autoSnapshot?: boolean
}

/** 最近一次已完结导出的结局（状态端点 lastRun 字段）：只有计数与时间；errMsg
 *  已在服务端经 Redactor 脱敏 + 截断（无路径无令牌），只作失败类别下的次要
 *  详情行，绝不直出 toast（健壮性红线——失败提示按 errCode 走 i18n） */
export interface DiagnosticsExportLastRun {
  startedAt: string
  durationMs: number
  bytes: number
  entries: number
  /** plan_failed | write_failed | client_aborted；成功为空 */
  errCode?: string
  errMsg?: string
}

/** 导出状态快照（GET /api/system/diagnostics/export/status，P-20261223-2 S3）：
 *  只有计数与时间——运行态/冷却/上次结局，前端排队等待与成败如实提示的数据源 */
export interface DiagnosticsExportStatus {
  running: boolean
  /** 运行中才有（acquire 时刻）；空闲省略 */
  startedAt?: string
  /** 运行中 = 已进行毫秒；空闲 0 */
  elapsedMs: number
  /** 闸门空闲时的冷却余量（运行中是 409-busy 不走冷却）；无冷却 0 */
  cooldownRemainingMs: number
  /** 最近一次已完结导出的结局；尚无完结记录（进程启动后没跑过）缺席 */
  lastRun?: DiagnosticsExportLastRun
}

/**
 * 导出状态只读面（P-20261223-2 S4）：前端导出流程先查此端点排队（running/冷却
 * 等待），触发直链后轮询 lastRun 如实提示成败。旧后端无此端点（404）→ 支持判定
 * 按实例基址分桶缓存（本机 /api 与远程 /proxy/<id>/api 是不同后端，版本可各自
 * 不同），SPA 会话内每实例至多探一次、不每次导出多一跳；非 404 失败（网络抖动
 * 等）不缓存——下次导出再探。返回 null = 状态面不可用，调用方降级现状
 * （直链 + 「已开始下载」，成败只在浏览器下载条）。
 * 404 探测走 silentStatuses（P-20261205-1）：不弹 toast/不刷 console，错误中心
 * 照常入账（整请求 silent 会把条目标 silent、诊断导出滤除——预期 404 不是静默故障）
 */
const exportStatusSupportByBase = new Map<string, boolean>()

export function resetDiagnosticsExportStatusSupport(): void {
  exportStatusSupportByBase.clear()
}

export async function fetchDiagnosticsExportStatus(): Promise<DiagnosticsExportStatus | null> {
  const base = instanceApiBase()
  if (exportStatusSupportByBase.get(base) === false) return null
  try {
    const res = await api.get<{ data: DiagnosticsExportStatus }>(
      '/system/diagnostics/export/status',
      { silentStatuses: [404] },
    ) as unknown as { data?: DiagnosticsExportStatus }
    exportStatusSupportByBase.set(base, true)
    return res.data ?? null
  } catch (e) {
    if ((e as { status?: number } | null)?.status === 404) {
      exportStatusSupportByBase.set(base, false)
    }
    return null
  }
}

/** 自动快照存档条目（服务端 snap-<ts>.json 的投影） */
export interface AutoSnapshotEntry {
  file: string
  generatedAt: string
  trigger: 'periodic' | 'stall-recovery' | string
  bytes: number
  /** stall-recovery 快照的触发停顿记录（periodic 无此字段） */
  stall?: { suspect: string; durationMs: number; startedAt?: string } | null
}

/** 自动快照目录投影（GET /api/system/diagnostics/auto-snapshots） */
export interface AutoSnapshotListReport {
  dir: string
  enabled: boolean
  intervalMin: number
  count: number
  totalBytes: number
  /** 解析失败份数（坏文件浮出，不静默消失） */
  corrupt: number
  items: AutoSnapshotEntry[]
  latest?: AutoSnapshotEntry
  /** 无有效快照时的缺席缘由（「缺席即证据」） */
  latestReason?: string
}

export const diagnosticsApi = {
  /** 体量预览（不打包）：先看有多大再决定拉不拉——`?probe=1` */
  probe: (params?: DiagnosticsExportParams, config?: AxiosRequestConfig) =>
    api.get<{ data: DiagnosticsProbe }>('/system/diagnostics/export', { params: { ...params, probe: 1 }, ...config }) as unknown as Promise<{ data?: DiagnosticsProbe }>,
  /** 导出直链（同源原生 GET；远程实例经 /proxy 前缀由实例令牌鉴权） */
  exportUrl: (params?: DiagnosticsExportParams): string => {
    const q = new URLSearchParams()
    if (params?.days && params.days > 0) q.set('days', String(params.days))
    if (params?.mask === false) q.set('mask', '0')
    if (params?.deep) q.set('deep', '1')
    // 条件携带只表达「带参数」意图：true→clientReport=1，缺省不带参数
    if (params?.clientReport) q.set('clientReport', '1')
    // 终端事件取证腿（P-20261207-3）：同族条件携带
    if (params?.terminalEvents) q.set('terminalEvents', '1')
    // 自动快照附带缺省开：false 才显式带 autoSnapshot=0（P-20261127-6）
    if (params?.autoSnapshot === false) q.set('autoSnapshot', '0')
    const qs = q.toString()
    return `${instanceApiBase()}/system/diagnostics/export${qs ? `?${qs}` : ''}`
  },
  /** 自动快照清单（P-20261127-6 S5）：诊断面板状态行 + agent 判读崩溃前取证 */
  autoSnapshots: (config?: AxiosRequestConfig) =>
    api.get<{ data: AutoSnapshotListReport }>('/system/diagnostics/auto-snapshots', config) as unknown as Promise<{ data?: AutoSnapshotListReport }>,
  /** 最新快照直链（同源原生 GET；服务端解析固定文件名，无按名遍历面） */
  latestAutoSnapshotUrl(): string {
    return `${instanceApiBase()}/system/diagnostics/auto-snapshots/latest`
  },
  /**
   * 浏览器侧诊断报告上传（P-20261126-2 P-2b / P-20261127-1 修订）：调用点
   * ①「导出浏览器诊断」本地下载保底后异步附带；②「导出诊断包」直链前恒先
   * 同步附带（成功才带 clientReport=1）——均为显式点击触发，零自动后台申报。
   * 服务端 typed 白名单收口后进 5 分钟会话窗内存（纯内存、重启即清）。载荷 =
   * server 作用域裁剪版（buildServerClientReport），**不要**直接送本地全量
   * payload。失败不阻断（silent + 3s 超时由调用点给）
   */
  postClientReport: (payload: ServerClientReportPayload, config?: AxiosRequestConfig) =>
    api.post('/system/diagnostics/client-report', payload, config) as unknown as Promise<{ data?: { ok?: boolean } }>,

  /**
   * 终端事件取证上传（P-20261207-3）：「导出诊断包」同批双 POST 的终端事件腿
   * ——串行于 client-report 之后（复用其响应种下的 sc_diag_session cookie，
   * 服务端同 sid 记账不重铸）。载荷 = buildTerminalEventsReport 裁剪版（最新
   * 50 条），**不要**直接送本地全量环。失败不阻断（silent + 3s 超时由调用点给；
   * 旧服务端 404 → 调用点降级为不带 terminalEvents 参数照常导出）
   */
  postTerminalEvents: (payload: ServerTerminalEventsPayload, config?: AxiosRequestConfig) =>
    api.post('/system/diagnostics/terminal-events', payload, config) as unknown as Promise<{ data?: { ok?: boolean } }>,
}
