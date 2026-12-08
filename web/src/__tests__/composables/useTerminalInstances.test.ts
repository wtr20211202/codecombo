import { describe, it, expect } from 'vitest'
import { createPaneRefRegistry } from '@/composables/useTerminalInstances'

// paneRefs 登记 token 化单测（P-20261127-4 竞态修复）：ref(null) 空摘按令牌比对。
// 竞态背景见 createPaneRefRegistry 头注——分屏 secondary 创建广播先于 panes 归属
// 到达时，ghost tab 短暂挂载同会话 pane，其卸载 ref(null) 在 keyed diff 摘除序里
// 晚于真身 pane 的注册，无比对会误摘真身登记（paneRefs 对该 pane 永久缺账）。
// 与 disposeInstance 的 ownerTerm 守卫同款所有权纪律，此处钉红绿序。

describe('createPaneRefRegistry 空摘所有权比对（P-20261127-4）', () => {
  it('登记与正常摘账：set 可见、真卸载（最后登记者自己的 null）摘除', () => {
    const reg = createPaneRefRegistry<{ id: string }>()
    const r1 = reg.refFn('p1')
    const el1 = { id: 'el1' }
    r1(el1)
    expect(reg.refs.get('p1')).toBe(el1)
    r1(null)
    expect(reg.refs.has('p1')).toBe(false)
  })

  it('同键换身份 churn（Vue 旧(null)+新(el) 成对回调）：换登记后仍在册', () => {
    const reg = createPaneRefRegistry<{ id: string }>()
    const rA = reg.refFn('p1')
    const elA = { id: 'elA' }
    rA(elA)
    // 重渲染 → 新闭包身份：旧 null 先到，新 el 后到
    const rB = reg.refFn('p1')
    rA(null)
    expect(reg.refs.has('p1')).toBe(false)
    const elB = { id: 'elB' }
    rB(elB)
    expect(reg.refs.get('p1')).toBe(elB)
  })

  it('ghost 竞态序（红）：ghost 先登记、真身后登记覆盖、ghost 卸载 null 不得误摘真身', () => {
    const reg = createPaneRefRegistry<{ id: string }>()
    // ghost tab 的 pane 先挂载登记
    const ghost = reg.refFn('sec')
    const elGhost = { id: 'ghost' }
    ghost(elGhost)
    // 真身 pane 后挂载登记（同键覆盖）
    const real = reg.refFn('sec')
    const elReal = { id: 'real' }
    real(elReal)
    expect(reg.refs.get('sec')).toBe(elReal)
    // keyed diff 摘除序：ghost 卸载的 ref(null) 晚于真身注册——修复前此处
    // 无条件按 key 摘账，paneRefs 对 secondary 从此缺账
    ghost(null)
    expect(reg.refs.get('sec')).toBe(elReal)
    // 真身自己卸载才真摘
    real(null)
    expect(reg.refs.has('sec')).toBe(false)
  })

  it('多 pane 并存：互不串账（token 按 paneId 分桶）', () => {
    const reg = createPaneRefRegistry<{ id: string }>()
    const rA = reg.refFn('a')
    const rB = reg.refFn('b')
    rA({ id: 'ea' })
    rB({ id: 'eb' })
    expect(reg.refs.get('a')).toEqual({ id: 'ea' })
    expect(reg.refs.get('b')).toEqual({ id: 'eb' })
    rA(null)
    expect(reg.refs.has('a')).toBe(false)
    expect(reg.refs.get('b')).toEqual({ id: 'eb' })
  })
})
