import { describe, it, expect, beforeEach, vi, type Mock } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { createDiscreteApi } from 'naive-ui'
import { useLayoutLockStore } from '@/stores/layoutLock'

// 布局锁定 store 单测（P-20261003-180）：toggle 即时落盘 / interceptDrag 统一
// 短路语义 / body 类随动（CSS 反馈面唯一挂点）/ bootstrap 快照恢复形状防御。
// 拖拽 handler 侧的接线（各 splitter/tab/树入口）由 e2e layout-lock.spec 覆盖
const saveLayoutLocked = vi.hoisted(() => vi.fn())
vi.mock('@/stores/uiState', () => ({
  useUIStateStore: () => ({ saveLayoutLocked }),
}))

describe('layoutLock store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    saveLayoutLocked.mockReset()
    saveLayoutLocked.mockResolvedValue(undefined)
    document.body.classList.remove('sc-layout-locked')
  })

  it('toggle 即时落盘：开→locked+saveLayoutLocked(true)，关→归位+save(false)', () => {
    const store = useLayoutLockStore()
    expect(store.locked).toBe(false)
    store.toggle()
    expect(store.locked).toBe(true)
    expect(saveLayoutLocked).toHaveBeenCalledWith(true)
    store.toggle()
    expect(store.locked).toBe(false)
    expect(saveLayoutLocked).toHaveBeenCalledWith(false)
  })

  it('persist 失败静默：状态仍翻转（会话内生效，下次 toggle 重试）', async () => {
    saveLayoutLocked.mockRejectedValue(new Error('network down'))
    const store = useLayoutLockStore()
    store.toggle()
    await Promise.resolve()
    expect(store.locked).toBe(true)
  })

  it('interceptDrag：未锁定放行（不碰事件），锁定时短路 + preventDefault', () => {
    const store = useLayoutLockStore()
    const ev = { preventDefault: vi.fn() }
    expect(store.interceptDrag(ev)).toBe(false)
    expect(ev.preventDefault).not.toHaveBeenCalled()
    store.setLocked(true)
    expect(store.interceptDrag(ev)).toBe(true)
    expect(ev.preventDefault).toHaveBeenCalledTimes(1)
    // 无事件形态（纯布尔查询的调用方）不炸
    expect(store.interceptDrag()).toBe(true)
  })

  it('锁定短路轻提示（P-20261204-2 S2②）：命中弹一次、5s 窗内不刷屏、窗后可再弹', () => {
    vi.useFakeTimers()
    try {
      // 跳出先前用例占用的去重窗（shouldShowToast 模块级 lastShown 为真实时钟）
      vi.setSystemTime(Date.now() + 10_000)
      const discreteMock = vi.mocked(createDiscreteApi)
      // 断言面按本用例增量取（discrete/message mock 跨用例共享，先前用例可能已弹过）
      const warnings = () => discreteMock.mock.results.flatMap((r) => {
        const msg = (r.value as { message?: { warning?: Mock } }).message
        return msg?.warning?.mock.calls.map(c => c[0]) ?? []
      })
      const before = warnings().length
      const store = useLayoutLockStore()
      store.setLocked(true)
      const ev = { preventDefault: vi.fn() }
      expect(store.interceptDrag(ev)).toBe(true)
      expect(warnings().slice(before)).toEqual(['布局已锁定，拖拽被禁用（顶栏锁图标可解锁）'])
      // 窗口内连续命中（多 handler 先后短路/连续误触）不重复弹
      store.interceptDrag(ev)
      expect(warnings().slice(before)).toHaveLength(1)
      // 窗口过后重新命中可再提示
      vi.setSystemTime(Date.now() + 6_000)
      store.interceptDrag(ev)
      expect(warnings().slice(before)).toHaveLength(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('body 类随动：锁定加 sc-layout-locked，解锁移除', async () => {
    // watch 默认 pre-flush（下一 tick 落 DOM）——类只做观感反馈，守卫读 locked 本值
    const { nextTick } = await import('vue')
    const store = useLayoutLockStore()
    store.setLocked(true)
    await nextTick()
    expect(document.body.classList.contains('sc-layout-locked')).toBe(true)
    store.setLocked(false)
    await nextTick()
    expect(document.body.classList.contains('sc-layout-locked')).toBe(false)
  })

  it('restoreFromState 形状防御：true 恢复锁定，非 true/缺键/ null 一律未锁定，且不回写', () => {
    const store = useLayoutLockStore()
    store.restoreFromState({ layoutLock: { locked: true } })
    expect(store.locked).toBe(true)
    store.restoreFromState({ layoutLock: { locked: 'yes' as unknown as boolean } })
    expect(store.locked).toBe(false)
    store.restoreFromState({ layoutLock: {} })
    expect(store.locked).toBe(false)
    store.restoreFromState(null)
    expect(store.locked).toBe(false)
    store.restoreFromState({ layoutLock: { locked: true } })
    expect(saveLayoutLocked).not.toHaveBeenCalled() // 恢复出的状态不是本页变更
  })
})
