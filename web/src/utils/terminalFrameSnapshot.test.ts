import { beforeEach, describe, expect, it, vi } from 'vitest'
import { FRAME_SNAPSHOT_MAX_CHARS, serializeVisibleFrame, type SnapshotTermLike } from './terminalFrameSnapshot'

// addon-serialize 可编程 mock：serializeScript 决定行为——
//   'range-ok'    range 序列化成功回 RANGE-VIEWPORT
//   'range-throw' 带 range 的调用抛错（退化路径触发），无参调用回 FALLBACK-FULL
//   'all-throw'   全部抛错（→ null）
//   'echo'        恒回 serializeReturn（超限/空串分支用）
let serializeScript: 'range-ok' | 'range-throw' | 'all-throw' | 'echo' = 'echo'
let serializeReturn = 'ECHO-FULL'
const serializeOptions: unknown[] = []

vi.mock('@xterm/addon-serialize', () => ({
  SerializeAddon: class {
    serialize(options?: unknown): string {
      serializeOptions.push(options)
      if (serializeScript === 'range-throw' && options && typeof options === 'object' && 'range' in options) {
        throw new Error('range serialize unavailable')
      }
      if (serializeScript === 'all-throw') throw new Error('serialize unavailable')
      if (serializeScript === 'range-ok') return 'RANGE-VIEWPORT'
      return serializeReturn
    }
    dispose(): void {}
  },
}))

function makeTerm(rows: number, baseY: number): SnapshotTermLike {
  return {
    rows,
    buffer: { active: { baseY } },
    loadAddon: () => ({}),
  }
}

describe('terminalFrameSnapshot LRU 重挂末帧快照（P-20261207-2 S3②）', () => {
  beforeEach(() => {
    serializeScript = 'echo'
    serializeReturn = 'ECHO-FULL'
    serializeOptions.length = 0
  })

  it('range 序列化取视口绝对行：start=baseY、end=baseY+rows-1', () => {
    serializeScript = 'range-ok'
    expect(serializeVisibleFrame(makeTerm(24, 100))).toBe('RANGE-VIEWPORT')
    expect(serializeOptions[0]).toEqual({ range: { start: 100, end: 123 } })
  })

  it('退化路径：range 抛错 → 全量序列化按行截尾保末屏（rows 行）', () => {
    serializeScript = 'range-throw'
    serializeReturn = Array.from({ length: 30 }, (_, i) => `line-${i}`).join('\n')
    const out = serializeVisibleFrame(makeTerm(5, 50))
    expect(out!.split('\n')).toEqual(['line-25', 'line-26', 'line-27', 'line-28', 'line-29'])
    // 第二次调用（退化）无 range 参数
    expect(serializeOptions[1]).toBeUndefined()
  })

  it('全量也抛错 → null（重挂退回现行为，绝不抛出打断 dispose）', () => {
    serializeScript = 'all-throw'
    expect(serializeVisibleFrame(makeTerm(24, 0))).toBeNull()
  })

  it('超限宁缺毋滥：序列化结果超 FRAME_SNAPSHOT_MAX_CHARS → null；空串 → null', () => {
    serializeReturn = 'x'.repeat(FRAME_SNAPSHOT_MAX_CHARS + 1)
    expect(serializeVisibleFrame(makeTerm(24, 0))).toBeNull()
    serializeReturn = ''
    expect(serializeVisibleFrame(makeTerm(24, 0))).toBeNull()
  })

  it('rows 非法（0/NaN）→ null', () => {
    serializeScript = 'range-ok'
    expect(serializeVisibleFrame(makeTerm(0, 0))).toBeNull()
    expect(serializeVisibleFrame({ rows: Number.NaN, buffer: { active: { baseY: 0 } }, loadAddon: () => ({}) })).toBeNull()
  })
})
