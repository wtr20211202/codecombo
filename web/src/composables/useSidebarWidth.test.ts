import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useSidebarWidth } from './useSidebarWidth'

// 通用侧栏宽度 resizer（P-20261106-5 自 useAgentTerminalSidebarWidth 泛化）：
// 拖拽/键盘/复位的宽度记忆全走 safeStorage（真实 localStorage 读回闭环）。
// jsdom PointerEvent 缺失：pointer 事件链用 MouseEvent 等价驱动（composable
// 只消费 button/clientX，与 useAgentTerminalFloat.test.ts 同款手法）。
const KEY = 'sc.test.sidebarWidth'

function pointer(type: string, x: number): PointerEvent {
  return new MouseEvent(type, { button: 0, clientX: x }) as unknown as PointerEvent
}

function make() {
  return useSidebarWidth({ storageKey: KEY, min: 200, max: 480, defaultWidth: 260 })
}

/** 拖一把：按住 x=500 → 移到 x=640 → 松开（260 + 140 = 400） */
function drag(f: ReturnType<typeof make>): void {
  f.onResizeDown(pointer('pointerdown', 500))
  window.dispatchEvent(pointer('pointermove', 640))
  window.dispatchEvent(pointer('pointerup', 640))
}

// 拖拽入口经 layoutLock.interceptDrag（布局锁定短路），需激活 pinia
beforeEach(() => {
  setActivePinia(createPinia())
})

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
})

describe('useSidebarWidth（拖拽 + 宽度记忆 + 钳制 + 复位/微调）', () => {
  it('拖拽松开持久化宽度（真实 localStorage 写入读回）', () => {
    const f = make()
    drag(f)
    expect(f.width.value).toBe(400)
    expect(localStorage.getItem(KEY)).toBe('400')
  })

  it('拖拽超出钳制界收在 max（左拖收在 min）', () => {
    const f = make()
    f.onResizeDown(pointer('pointerdown', 500))
    window.dispatchEvent(pointer('pointermove', 900))
    window.dispatchEvent(pointer('pointerup', 900))
    expect(f.width.value).toBe(480)
    f.onResizeDown(pointer('pointerdown', 500))
    window.dispatchEvent(pointer('pointermove', 100))
    window.dispatchEvent(pointer('pointerup', 100))
    expect(f.width.value).toBe(200)
    expect(localStorage.getItem(KEY)).toBe('200')
  })

  it('load 恢复持久化宽度并对越界存量值钳制（旧数据面兼容）', () => {
    localStorage.setItem(KEY, '380')
    const f = make()
    f.load()
    expect(f.width.value).toBe(380)
    localStorage.setItem(KEY, '50')
    const g = make()
    g.load()
    expect(g.width.value).toBe(200)
  })

  it('nudge 步进即落盘；已达边界时静默不动不重复写', () => {
    const f = make()
    f.nudge(16)
    expect(f.width.value).toBe(276)
    expect(localStorage.getItem(KEY)).toBe('276')
    f.width.value = 480
    const spy = vi.spyOn(window.localStorage, 'setItem')
    f.nudge(16)
    expect(f.width.value).toBe(480)
    expect(spy).not.toHaveBeenCalled()
  })

  it('resetToDefault 恢复默认宽度并落盘', () => {
    const f = make()
    drag(f)
    expect(f.width.value).toBe(400)
    f.resetToDefault()
    expect(f.width.value).toBe(260)
    expect(localStorage.getItem(KEY)).toBe('260')
  })

  it('非左键 pointerdown 不启动拖拽', () => {
    const f = make()
    const right = new MouseEvent('pointerdown', { button: 2, clientX: 500 }) as unknown as PointerEvent
    f.onResizeDown(right)
    window.dispatchEvent(pointer('pointermove', 700))
    expect(f.width.value).toBe(260)
  })
})

// ============== 拖拽健壮性（P-20261204-2：capture/pointercancel/blur/边界反馈） ==============

/** 事件对象可挂 pointerId/currentTarget 的 pointer 事件（jsdom 无 PointerEvent） */
function pointerEvt(type: string, x: number, opts: { pointerId?: number; currentTarget?: Element } = {}): PointerEvent {
  const ev = new MouseEvent(type, { button: 0, clientX: x }) as unknown as PointerEvent
  if (opts.pointerId !== undefined) (ev as unknown as { pointerId: number }).pointerId = opts.pointerId
  if (opts.currentTarget) Object.defineProperty(ev, 'currentTarget', { value: opts.currentTarget, configurable: true })
  return ev
}

/** setPointerCapture/releasePointerCapture 桩（jsdom 无捕获 API 时按缺省态还原） */
function stubCapture() {
  const proto = Element.prototype as unknown as Record<string, unknown>
  const origSet = proto.setPointerCapture
  const origRel = proto.releasePointerCapture
  const setCap = vi.fn()
  const relCap = vi.fn()
  proto.setPointerCapture = setCap
  proto.releasePointerCapture = relCap
  return {
    setCap,
    relCap,
    restore() {
      if (origSet === undefined) delete proto.setPointerCapture
      else proto.setPointerCapture = origSet
      if (origRel === undefined) delete proto.releasePointerCapture
      else proto.releasePointerCapture = origRel
    },
  }
}

describe('useSidebarWidth 拖拽健壮性（P-20261204-2）', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
    document.body.style.userSelect = ''
  })

  it('down 时对把手 setPointerCapture、up 显式 release（指针捕获链）', () => {
    const cap = stubCapture()
    try {
      const f = make()
      const el = document.createElement('div')
      f.onResizeDown(pointerEvt('pointerdown', 500, { pointerId: 7, currentTarget: el }))
      expect(cap.setCap).toHaveBeenCalledWith(7)
      window.dispatchEvent(pointerEvt('pointermove', 640))
      window.dispatchEvent(pointerEvt('pointerup', 640))
      expect(cap.relCap).toHaveBeenCalledWith(7)
      expect(f.resizing.value).toBe(false)
    } finally {
      cap.restore()
    }
  })

  it('环境缺捕获 API（jsdom 现状）down 不炸，window 级监听照常拖拽', () => {
    const proto = Element.prototype as unknown as Record<string, unknown>
    const orig = proto.setPointerCapture
    delete proto.setPointerCapture
    try {
      const f = make()
      const el = document.createElement('div')
      f.onResizeDown(pointerEvt('pointerdown', 500, { pointerId: 1, currentTarget: el }))
      window.dispatchEvent(pointerEvt('pointermove', 640))
      window.dispatchEvent(pointerEvt('pointerup', 640))
      expect(f.width.value).toBe(400)
    } finally {
      if (orig !== undefined) proto.setPointerCapture = orig
    }
  })

  it('setPointerCapture 抛错（pointerId 失活 NotFoundError）不阻断拖拽主链路', () => {
    const proto = Element.prototype as unknown as Record<string, unknown>
    const orig = proto.setPointerCapture
    proto.setPointerCapture = () => {
      throw new DOMException('NotFoundError', 'NotFoundError')
    }
    try {
      const f = make()
      const el = document.createElement('div')
      f.onResizeDown(pointerEvt('pointerdown', 500, { pointerId: 9, currentTarget: el }))
      window.dispatchEvent(pointerEvt('pointermove', 640))
      window.dispatchEvent(pointerEvt('pointerup', 640))
      expect(f.width.value).toBe(400)
    } finally {
      if (orig === undefined) delete proto.setPointerCapture
      else proto.setPointerCapture = orig
    }
  })

  it('pointercancel（触屏手势接管）统一 teardown：拖拽态清零+选择抑制恢复+后续 move 不跟随', () => {
    const f = make()
    f.onResizeDown(pointerEvt('pointerdown', 500))
    window.dispatchEvent(pointerEvt('pointermove', 600))
    expect(f.width.value).toBe(360)
    window.dispatchEvent(pointerEvt('pointercancel', 600))
    expect(f.resizing.value).toBe(false)
    expect(f.atClampEdge.value).toBe('none')
    expect(document.body.style.userSelect).toBe('')
    window.dispatchEvent(pointerEvt('pointermove', 700))
    expect(f.width.value).toBe(360)
  })

  it('window blur 兜底 teardown（Alt-Tab/窗外失焦不粘滞）', () => {
    const f = make()
    f.onResizeDown(pointerEvt('pointerdown', 500))
    window.dispatchEvent(new Event('blur'))
    expect(f.resizing.value).toBe(false)
    expect(document.body.style.userSelect).toBe('')
    window.dispatchEvent(pointerEvt('pointermove', 700))
    expect(f.width.value).toBe(260)
  })

  it('dispose 摘除 pointercancel/blur 兜底监听（卸载后事件不触拖拽链）', () => {
    const f = make()
    f.onResizeDown(pointerEvt('pointerdown', 500))
    f.dispose()
    expect(document.body.style.userSelect).toBe('')
    // dispose 后再派发兜底事件：drag 已清空，链路为无害空操作
    expect(() => {
      window.dispatchEvent(new Event('blur'))
      window.dispatchEvent(pointerEvt('pointercancel', 640))
    }).not.toThrow()
    expect(f.resizing.value).toBe(false)
    expect(f.width.value).toBe(260)
  })

  it('atClampEdge：越 max 置 max、回入区间归 none、越 min 置 min、松开复位', () => {
    const f = make()
    f.onResizeDown(pointerEvt('pointerdown', 500)) // w=260
    window.dispatchEvent(pointerEvt('pointermove', 800)) // raw 560 > 480
    expect(f.width.value).toBe(480)
    expect(f.atClampEdge.value).toBe('max')
    window.dispatchEvent(pointerEvt('pointermove', 600)) // raw 360 回入区间
    expect(f.atClampEdge.value).toBe('none')
    window.dispatchEvent(pointerEvt('pointermove', 200)) // raw -40 < 200
    expect(f.width.value).toBe(200)
    expect(f.atClampEdge.value).toBe('min')
    window.dispatchEvent(pointerEvt('pointerup', 200))
    expect(f.atClampEdge.value).toBe('none')
  })
})
