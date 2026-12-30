import { describe, expect, it } from 'vitest'
import { focusSiblingTab, navigateTree, onTabsWheel, revealRow } from '../utils/workspaceScroll'

describe('工作区滚动', () => {
  it('翻页保留一行，索引钳制到有效区间', () => {
    const el = document.createElement('div')
    Object.defineProperty(el, 'clientHeight', { value: 100 })
    const move = (key: string, from: number) => navigateTree(new KeyboardEvent('keydown', { key }), el, 20, from, 12)
    expect(move('Home', 5)).toBe(0)
    expect(move('End', 1)).toBe(11)
    expect(move('ArrowDown', 11)).toBe(11)
    expect(move('ArrowUp', 0)).toBe(0)
    expect(move('PageUp', 7)).toBe(3)
    expect(move('PageDown', 3)).toBe(7)
    expect(move('Enter', 1)).toBeUndefined()
  })

  it('标签键盘导航只移动焦点，组合键交还工作台', () => {
    const strip = document.createElement('div')
    const tabs = [0, 1, 2].map(() => {
      const tab = document.createElement('button')
      tab.setAttribute('role', 'tab')
      tab.addEventListener('keydown', focusSiblingTab)
      strip.append(tab)
      return tab
    })
    document.body.append(strip)
    try {
      tabs[0]!.focus()
      const press = (key: string, ctrlKey = false) => document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key, ctrlKey }))
      press('End')
      expect(document.activeElement).toBe(tabs[2])
      press('ArrowLeft')
      expect(document.activeElement).toBe(tabs[1])
      press('Home', true)
      expect(document.activeElement).toBe(tabs[1])
      press('Home')
      press('ArrowRight')
      expect(document.activeElement).toBe(tabs[1])
    } finally {
      strip.remove()
    }
  })

  it('行在视口内保持原位，越界只补齐缺少的部分', () => {
    const el = document.createElement('div')
    Object.defineProperty(el, 'clientHeight', { value: 100 })
    el.scrollTop = 25
    revealRow(el, 50, 30)
    expect(el.scrollTop).toBe(25)
    revealRow(el, 100, 40)
    expect(el.scrollTop).toBe(40)
    revealRow(el, 10, 30)
    expect(el.scrollTop).toBe(10)
    revealRow(el, -1, 30)
    expect(el.scrollTop).toBe(10)
    revealRow(el, 180, 120)
    expect(el.scrollTop).toBe(180)
  })

  it('横向滚动支持像素、行和页，边界和缩放保留默认行为', () => {
    const el = document.createElement('div')
    Object.defineProperties(el, { clientWidth: { value: 200 }, scrollWidth: { value: 500 } })
    el.addEventListener('wheel', onTabsWheel)
    const wheel = (init: WheelEventInit) =>
      el.dispatchEvent(new WheelEvent('wheel', { cancelable: true, deltaY: 1, ...init }))
    expect(wheel({ deltaY: -1 })).toBe(true)
    expect(wheel({ ctrlKey: true })).toBe(true)
    expect(wheel({ metaKey: true })).toBe(true)
    expect(wheel({ shiftKey: true })).toBe(true)
    expect(wheel({ deltaX: 12 })).toBe(true)
    expect(wheel({ deltaMode: 1 })).toBe(false)
    expect(el.scrollLeft).toBe(20)
    expect(wheel({ deltaMode: 2 })).toBe(false)
    expect(el.scrollLeft).toBe(220)
    expect(wheel({ deltaY: 80 })).toBe(false)
    expect(el.scrollLeft).toBe(300)
    expect(wheel({})).toBe(true)
  })
})
