import { beforeEach, describe, expect, it } from 'vitest'
import {
  VISIBILITY_HEAL_DEDUP_WINDOW_MS,
  healRectEquals,
  shouldSkipVisibilityHeal,
  type VisibilityHealGuardState,
} from './terminalVisibilityHealGuard'

const RECT = { left: 10, top: 20, width: 800, height: 400 }

function makeState(lastRect: typeof RECT | null, lastHealAt = 1000): VisibilityHealGuardState {
  return { lastRect, lastHealAt }
}

describe('terminalVisibilityHealGuard 可见性自愈去重守卫（P-20261207-2 S3① 评审必改②）', () => {
  beforeEach(() => {})

  it('例1 几何变保留：窗内但 bbox 变化 → 全链照旧（不跳）', () => {
    const state = makeState(RECT, 1000) // 刚自愈过（窗内）
    expect(shouldSkipVisibilityHeal({
      now: 1000 + VISIBILITY_HEAL_DEDUP_WINDOW_MS - 1,
      rect: { ...RECT, height: RECT.height + 1 }, // 面板拖高 1px
      state,
      pendingBytes: 0,
      remounted: false,
    })).toBe(false)
    // 位置挪动（同尺寸）同样算几何变化：不冒进吞掉
    expect(shouldSkipVisibilityHeal({
      now: 1000 + VISIBILITY_HEAL_DEDUP_WINDOW_MS - 1,
      rect: { ...RECT, top: RECT.top + 8 },
      state,
      pendingBytes: 0,
      remounted: false,
    })).toBe(false)
  })

  it('例2 窗内但几何相等跳过：四条全满足 → 跳过整条自愈链', () => {
    const state = makeState(RECT, 1000)
    expect(shouldSkipVisibilityHeal({
      now: 1000 + VISIBILITY_HEAL_DEDUP_WINDOW_MS - 1, // 窗内
      rect: { ...RECT }, // bbox 逐项相等
      state,
      pendingBytes: 0, // 无隐藏期回放
      remounted: false, // 非 LRU 重挂
    })).toBe(true)
  })

  it('例3 窗内有隐藏期积压写入不跳（评审必改②核心）：零积压是硬条件非时间近似', () => {
    const state = makeState(RECT, 1000)
    expect(shouldSkipVisibilityHeal({
      now: 1000 + VISIBILITY_HEAL_DEDUP_WINDOW_MS - 1,
      rect: { ...RECT }, // 几何相等
      state,
      pendingBytes: 128, // 隐藏期有回放——该自愈的存在理由恰是回放后的滚动区失步
      remounted: false,
    })).toBe(false)
    // 积压哪怕 1 字节也不跳
    expect(shouldSkipVisibilityHeal({
      now: 1000 + VISIBILITY_HEAL_DEDUP_WINDOW_MS - 1,
      rect: { ...RECT },
      state,
      pendingBytes: 1,
      remounted: false,
    })).toBe(false)
  })

  it('例4 重挂永不跳：其余三条全满足也照旧', () => {
    const state = makeState(RECT, 1000)
    expect(shouldSkipVisibilityHeal({
      now: 1000 + VISIBILITY_HEAL_DEDUP_WINDOW_MS - 1,
      rect: { ...RECT },
      state,
      pendingBytes: 0,
      remounted: true, // LRU 重挂走全量 scrollback 重放，自愈链是重挂语义一部分
    })).toBe(false)
  })

  it('出窗照旧：距上次自愈 ≥1.5s 即使几何相等也执行（防长间隔失步漏治）', () => {
    const state = makeState(RECT, 1000)
    expect(shouldSkipVisibilityHeal({
      now: 1000 + VISIBILITY_HEAL_DEDUP_WINDOW_MS, // 恰好出窗
      rect: { ...RECT },
      state,
      pendingBytes: 0,
      remounted: false,
    })).toBe(false)
  })

  it('首次自愈无基线照旧（fail-open）：lastRect=null 不跳', () => {
    expect(shouldSkipVisibilityHeal({
      now: 1000,
      rect: { ...RECT },
      state: makeState(null),
      pendingBytes: 0,
      remounted: false,
    })).toBe(false)
  })

  it('healRectEquals：四元组全等判等', () => {
    expect(healRectEquals(RECT, { ...RECT })).toBe(true)
    expect(healRectEquals(RECT, { ...RECT, width: RECT.width + 1 })).toBe(false)
    expect(healRectEquals(RECT, { ...RECT, left: RECT.left - 2 })).toBe(false)
  })
})
