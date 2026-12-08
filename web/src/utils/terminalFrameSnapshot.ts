// LRU 重挂末帧快照（P-20261207-2 S3②）：驱逐 dispose term 前把可视区序列化成
// 字节串，重挂 term.open 后立即回放——重挂恢复的「重放期短暂空白」窗（码内注释
// 亲述的既有语义）就此消除：用户从驱逐态切回时立刻看到末帧，服务端 scrollback
// 重放到达后再被 reset+重放替换（防双份）。
//
// 序列化用 SerializeAddon 的 range 模式只取视口行（addon-serialize 0.14.0
// typings 已含 ISerializeRange，动工前已静态确认）：快照体量 = 视口行数 ×
// 每行序列，几 KB 量级。退化路径 = 全量序列化按行截尾（range 序列化抛错时），
// 两者都失败返回 null——重挂退回现行为（空白窗+重放），快照是纯增强非依赖。
//
// 纯函数模块：不 import store/composable；vitest 经 vi.mock('@xterm/addon-serialize')
// 直测（range 参数/退化截尾/超限 null），真值行为由 e2e terminal-lru-release
// 守（重挂后上帧文本在场）。

import { SerializeAddon } from '@xterm/addon-serialize'
import type { Terminal } from '@xterm/xterm'

/** 快照体量上限：视口序列的正常量级在几 KB，64KB 已覆盖极端宽屏+富色彩行；
 *  超限宁缺毋滥（快照是视觉增强，不是数据通道） */
export const FRAME_SNAPSHOT_MAX_CHARS = 64 * 1024

/** 结构化最小面（真 Terminal 满足；测试传同形 stub） */
export interface SnapshotTermLike {
  rows: number
  buffer: { active: { baseY: number } }
  loadAddon(addon: { serialize(options?: unknown): string; dispose(): void }): unknown
}

/** 体量闸：空串/超限 → null（快照是视觉增强不是数据通道，宁缺毋滥） */
function cappedOrNull(snapshot: string): string | null {
  if (!snapshot || snapshot.length > FRAME_SNAPSHOT_MAX_CHARS) return null
  return snapshot
}

/**
 * 序列化当前可视区（baseY..baseY+rows-1 的绝对 buffer 行）。任何失败都返回
 * null（调用方按无快照继续），绝不抛——驱逐路径的失败不能打断 dispose。
 */
export function serializeVisibleFrame(term: SnapshotTermLike | Terminal): string | null {
  const rows = term.rows
  if (!Number.isFinite(rows) || rows < 1) return null
  const addon = new SerializeAddon()
  try {
    term.loadAddon(addon)
    // 视口绝对行：baseY = 未滚动时视口顶行的 buffer 行号（alt buffer 下同样成立，
    // 快照只求「用户此刻看到的帧」近似，不承诺滚动区完整）
    const baseY = term.buffer.active.baseY
    return cappedOrNull(addon.serialize({
      range: { start: baseY, end: Math.max(baseY, baseY + rows - 1) },
    }))
  } catch {
    // 退化路径：range 序列化不可用（旧版本 addon/异常 buffer 形态）→ 全量序列化
    // 按行截尾，保末屏
    try {
      const lines = addon.serialize().split('\n')
      return cappedOrNull(lines.slice(Math.max(0, lines.length - rows)).join('\n'))
    } catch {
      return null
    }
  } finally {
    try {
      addon.dispose()
    } catch { /* silent-by-design: 纯拆除类，序列化 addon 随用随弃 */ }
  }
}
