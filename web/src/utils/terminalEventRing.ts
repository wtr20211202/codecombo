// Pane 级终端事件环（P-20261207-2 S1）：终端渲染链可避免闪源的现场取证环。
// 「隔一会就闪」此前只有 WS 断连一类有观测面（wsLifecycle 环），重挂/可见性
// 自愈/风暴自愈/深度刷新/WebGL 降级这五类渲染侧闪源全靠猜——本环在既有代码
// 位各埋一行，把「闪的时刻终端在干什么」变成可导出、可与 wsLifecycle 并排
// 判读的时间线（断连环 vs 渲染闪源当场判别）。
//
// 记录语义（kind 一览，写入点见各埋点注释）：
//   lruRemount        LRU 驱逐后重挂（connect 消费驱逐标记时：快照保留/缺失 +
//                     [reconnecting] 反馈行是否已写）
//   visibilityHeal    可见性自愈（applied|skipped + 隐藏期积压字节 + 几何是否变化）
//   fitDeep           深度刷新（右键刷新/重绘按钮等用户意图治愈时刻）
//   stormHeal         写风暴落定自愈（episode 丢弃帧数）
//   redrawCall        权威重绘（tmux refresh-client 整屏重发）
//   webglContextLoss  WebGL 上下文丢失降级 DOM renderer（全画布重绘）
//   connectingOn|Off  pane 级 spinner（term-pane-loading）翻转
// WS socket 的开闭/关码不重复记——引用既有 wsLifecycle 环（browserDiagnostics
// 导出时两环并排），本环只记渲染/遮挡语义。
//
// 叶子模块：只依赖脱敏原语，不 import store/composable——反向依赖会让终端
// 组件与本模块成环（wsLifecycle 同哲学）。纯内存不落盘（UI 状态三车道无涉）。
// 环上限 80 从最旧丢：pane 事件频度低（自愈/重挂均为罕见路径），80 条覆盖
// 「导出前最后一个闪现周期」绰绰有余，且 O(1) append + 截界零热路径开销。

import { truncateChars } from './diagSanitize'

export const TERMINAL_EVENT_LIMIT = 80
const DETAIL_MAX = 200

export type TerminalEventKind =
  | 'lruRemount'
  | 'visibilityHeal'
  | 'fitDeep'
  | 'stormHeal'
  | 'redrawCall'
  | 'webglContextLoss'
  | 'connectingOn'
  | 'connectingOff'

export interface TerminalEventEntry {
  ts: string
  kind: TerminalEventKind
  /** 模板化后的会话 id（长 hex/数字段打码；无内容字节） */
  sessionId: string
  /** 固定词汇表构造的细节串（计数/布尔/枚举，捕获点就地截断） */
  detail?: string
}

let entries: TerminalEventEntry[] = []

/**
 * 会话 id 模板化：≥8 位 hex 段（含纯数字——数字皆合法 hex 字符）与 ≥7 位纯数字段
 * 打码，低熵短段保留——tmux 名（sc-<8hex项目指纹>-<6hex随机尾>）的项目指纹段
 * 被打掉、随机尾保留：诊断 JSON 会被外发（与 wsLifecycle 脱敏口径同源），但同一
 * 导出内不同会话仍可分辨（取证价值所在）。绝不收终端输出字节。
 */
export function sanitizeTerminalSessionId(raw: string): string {
  return truncateChars(
    raw
      .replace(/[0-9a-f]{8,}/gi, ':id')
      .replace(/\d{7,}/g, ':n'),
    64,
  )
}

/**
 * 记录一次终端事件（叶子入口）。detail 只应由调用方以固定词汇表构造
 * （计数/布尔/枚举），入库前统一截断——绝不收终端输出字节。
 */
export function recordTerminalEvent(kind: TerminalEventKind, sessionId: string, detail?: string): void {
  entries.unshift({
    ts: new Date().toISOString(),
    kind,
    sessionId: sanitizeTerminalSessionId(sessionId),
    detail: detail ? truncateChars(detail, DETAIL_MAX) : undefined,
  })
  if (entries.length > TERMINAL_EVENT_LIMIT) entries.length = TERMINAL_EVENT_LIMIT
}

/** 只读快照（拷贝条目，消费方改不坏环；unshift 序 = 最新优先） */
export function getTerminalEventEntries(): TerminalEventEntry[] {
  return entries.map((e) => ({ ...e }))
}

export function clearTerminalEvents(): void {
  entries = []
}

/** 各 kind 计数（flicker 调试面终端段行用；visibilityHeal 的 skipped 单列） */
export interface TerminalEventCounts {
  lruRemount: number
  visibilityHeal: number
  visibilityHealSkip: number
  fitDeep: number
  stormHeal: number
  redrawCall: number
  webglContextLoss: number
  connectingOn: number
  connectingOff: number
}

export function getTerminalEventCounts(): TerminalEventCounts {
  const counts: TerminalEventCounts = {
    lruRemount: 0,
    visibilityHeal: 0,
    visibilityHealSkip: 0,
    fitDeep: 0,
    stormHeal: 0,
    redrawCall: 0,
    webglContextLoss: 0,
    connectingOn: 0,
    connectingOff: 0,
  }
  for (const e of entries) {
    counts[e.kind]++
    if (e.kind === 'visibilityHeal' && e.detail?.startsWith('skipped')) counts.visibilityHealSkip++
  }
  return counts
}
