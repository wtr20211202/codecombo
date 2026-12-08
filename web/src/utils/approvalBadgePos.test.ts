import { beforeEach, describe, expect, it } from 'vitest'
import { APPROVAL_BADGE_POS_KEY, approvalBadgePos, clampBadgePos, clearBadgePos, loadBadgePos, saveBadgePos } from './approvalBadgePos'

/**
 * 放行徽标收起色点位置工具单测（P-20261203-2）：钳制边界 / 存取往返 /
 * 脏数据防御 / 复位清键。模块级 ref approvalBadgePos 是 badge 拖动与设置
 * 复位的共享事实源，写函数推进 ref 的行为一并钉住。
 */
describe('clampBadgePos', () => {
  it('视口内坐标原样返回', () => {
    expect(clampBadgePos({ x: 100, y: 200 })).toEqual({ x: 100, y: 200 })
  })

  it('出界钳制到视口内并留 4px 边距（jsdom 视口 1024x768，点 24px）', () => {
    expect(clampBadgePos({ x: -50, y: -50 })).toEqual({ x: 4, y: 4 })
    expect(clampBadgePos({ x: 99999, y: 99999 })).toEqual({ x: 1024 - 24 - 4, y: 768 - 24 - 4 })
  })
})

describe('saveBadgePos / clearBadgePos（模块级 ref 与落盘同步）', () => {
  beforeEach(() => {
    window.localStorage.clear()
    approvalBadgePos.value = null
  })

  it('save 写入 safeStorage（JSON {x,y}）并推进 ref，出界值先钳制', () => {
    saveBadgePos({ x: 300, y: 400 })
    expect(approvalBadgePos.value).toEqual({ x: 300, y: 400 })
    expect(JSON.parse(window.localStorage.getItem(APPROVAL_BADGE_POS_KEY) || '')).toEqual({ x: 300, y: 400 })

    saveBadgePos({ x: -99, y: 99999 })
    expect(approvalBadgePos.value).toEqual({ x: 4, y: 768 - 24 - 4 })
    expect(JSON.parse(window.localStorage.getItem(APPROVAL_BADGE_POS_KEY) || '')).toEqual({ x: 4, y: 768 - 24 - 4 })
  })

  it('clear 清键并将 ref 归位 null（默认锚点语义）', () => {
    saveBadgePos({ x: 300, y: 400 })
    expect(window.localStorage.getItem(APPROVAL_BADGE_POS_KEY)).not.toBeNull()
    clearBadgePos()
    expect(approvalBadgePos.value).toBeNull()
    expect(window.localStorage.getItem(APPROVAL_BADGE_POS_KEY)).toBeNull()
  })
})

describe('loadBadgePos（模块 ref 初始化同源的形状防御面）', () => {
  it('未设置返回 null', () => {
    window.localStorage.clear()
    expect(loadBadgePos()).toBeNull()
  })

  it('脏 JSON / 非有限数坐标当未设置（回默认锚点不抛错）', () => {
    window.localStorage.setItem(APPROVAL_BADGE_POS_KEY, '{broken')
    expect(loadBadgePos()).toBeNull()
    window.localStorage.setItem(APPROVAL_BADGE_POS_KEY, JSON.stringify({ x: 'NaN', y: null }))
    expect(loadBadgePos()).toBeNull()
    window.localStorage.removeItem(APPROVAL_BADGE_POS_KEY)
  })

  it('合法坐标读回并钳制出界值（jsdom 视口 1024x768）', () => {
    window.localStorage.setItem(APPROVAL_BADGE_POS_KEY, JSON.stringify({ x: 500, y: 99999 }))
    expect(loadBadgePos()).toEqual({ x: 500, y: 768 - 24 - 4 })
    window.localStorage.removeItem(APPROVAL_BADGE_POS_KEY)
  })
})
