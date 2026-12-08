import { beforeEach, describe, expect, it } from 'vitest'
import {
  TERMINAL_EVENT_LIMIT,
  clearTerminalEvents,
  getTerminalEventCounts,
  getTerminalEventEntries,
  recordTerminalEvent,
  sanitizeTerminalSessionId,
} from './terminalEventRing'

describe('terminalEventRing pane 级终端事件环（P-20261207-2 S1）', () => {
  beforeEach(() => clearTerminalEvents())

  it('记录白名单字段：ts/kind/sessionId 模板化/detail 截断；unshift 序=最新优先', () => {
    recordTerminalEvent('visibilityHeal', 'sc-3faf2c1d-a1b2c3', 'applied pendingBytes=128 geom=changed')
    recordTerminalEvent('lruRemount', 'term-1796654818464227100')
    const got = getTerminalEventEntries()
    expect(got).toHaveLength(2)
    expect(got[0]!.kind).toBe('lruRemount')
    expect(got[0]!.sessionId).toBe('term-:id')
    expect(got[1]!.kind).toBe('visibilityHeal')
    expect(got[1]!.sessionId).toBe('sc-:id-a1b2c3')
    expect(got[1]!.detail).toBe('applied pendingBytes=128 geom=changed')
    expect(got[1]!.ts).toBeTruthy()
  })

  it('脱敏：UUID/长 hex/长数字段打码（低熵短段保留=导出内仍可分辨会话），detail 长串截断', () => {
    const uuid = '550e8400-e29b-41d4-a716-446655440000'
    recordTerminalEvent('stormHeal', uuid, `dropped=${'x'.repeat(500)}`)
    const e = getTerminalEventEntries()[0]!
    expect(e.sessionId).toBe(':id-e29b-41d4-a716-:id')
    expect(e.detail!.length).toBeLessThanOrEqual(200)
    expect(e.detail).not.toContain('x'.repeat(300))
  })

  it('环上限 80 从最旧丢；get 返回拷贝（消费方改不坏环）', () => {
    for (let i = 0; i < TERMINAL_EVENT_LIMIT + 10; i++) {
      recordTerminalEvent('redrawCall', `sc-session-${i}`)
    }
    const got = getTerminalEventEntries()
    expect(got).toHaveLength(TERMINAL_EVENT_LIMIT)
    expect(got[0]!.sessionId).toBe('sc-session-89') // 最新在环内
    // 最旧 10 条已丢：环内不再有 i=0 的条目
    expect(got.some((e) => e.sessionId === 'sc-session-0')).toBe(false)
    got[0]!.kind = 'fitDeep'
    expect(getTerminalEventEntries()[0]!.kind).toBe('redrawCall')
  })

  it('计数：visibilityHeal 的 skipped 单列、其余 kind 直加', () => {
    recordTerminalEvent('visibilityHeal', 's1', 'applied pendingBytes=0 geom=same')
    recordTerminalEvent('visibilityHeal', 's1', 'skipped pendingBytes=0 geom=same')
    recordTerminalEvent('visibilityHeal', 's1', 'skipped pendingBytes=0 geom=same')
    recordTerminalEvent('fitDeep', 's1')
    recordTerminalEvent('connectingOn', 's1')
    recordTerminalEvent('connectingOff', 's1')
    const c = getTerminalEventCounts()
    expect(c.visibilityHeal).toBe(3)
    expect(c.visibilityHealSkip).toBe(2)
    expect(c.fitDeep).toBe(1)
    expect(c.stormHeal).toBe(0)
    expect(c.connectingOn).toBe(1)
    expect(c.connectingOff).toBe(1)
  })

  it('clearTerminalEvents 清空（与 clearBrowserDiagnostics 同刻调用语义）', () => {
    recordTerminalEvent('webglContextLoss', 's1')
    clearTerminalEvents()
    expect(getTerminalEventEntries()).toHaveLength(0)
    expect(getTerminalEventCounts().webglContextLoss).toBe(0)
  })

  it('sanitizeTerminalSessionId：短 id 原样保留（诊断可读性优先），空串安全', () => {
    expect(sanitizeTerminalSessionId('')).toBe('')
    expect(sanitizeTerminalSessionId('abc')).toBe('abc')
    expect(sanitizeTerminalSessionId('sc-x')).toBe('sc-x')
    // 混合形态：高熵长段打码、短段保留
    expect(sanitizeTerminalSessionId('tmux-sc-abcdef12-345678')).toBe('tmux-sc-:id-345678')
  })
})
