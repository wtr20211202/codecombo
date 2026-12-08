import { afterEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { attachWakeRecovery, shouldWakeRecover } from './terminalWakeRecovery'

// 唤醒恢复（P-20261203-3）单测：纯判定钉语义 + 接线工厂在 jsdom 验证
// 「挂载→触发→detach 不再触发」全周期（useWebSocketBase.handleRecovery 对位）。

function fireVisibility(state: 'visible' | 'hidden'): void {
  Object.defineProperty(document, 'visibilityState', { value: state, configurable: true })
  document.dispatchEvent(new Event('visibilitychange'))
}

function fireOnline(): void {
  window.dispatchEvent(new Event('online'))
}

afterEach(() => {
  // 还原 visibilityState 定义，防污染其他用例的 document 假设
  Reflect.deleteProperty(document, 'visibilityState')
})

describe('shouldWakeRecover', () => {
  it('visible + failed/disconnected 态触发立即重连', () => {
    expect(shouldWakeRecover(true, false, 'visible')).toBe(true)
    expect(shouldWakeRecover(false, true, 'visible')).toBe(true)
    expect(shouldWakeRecover(true, true, 'visible')).toBe(true)
  })

  it('hidden 派发不触发（唤醒语义 = 回到可见）', () => {
    expect(shouldWakeRecover(true, true, 'hidden')).toBe(false)
    expect(shouldWakeRecover(true, false, 'hidden')).toBe(false)
    expect(shouldWakeRecover(false, true, 'hidden')).toBe(false)
  })

  it('健康连接（两态皆否）不触发', () => {
    expect(shouldWakeRecover(false, false, 'visible')).toBe(false)
  })
})

describe('attachWakeRecovery', () => {
  it('failed 态收到 visible 唤醒即调 retry（无 window focus 依赖）', () => {
    const failed = ref(true)
    const disconnected = ref(false)
    const retry = vi.fn()
    attachWakeRecovery({ isFailed: () => failed.value, isDisconnected: () => disconnected.value, retry })
    fireVisibility('visible')
    expect(retry).toHaveBeenCalledTimes(1)
  })

  it('disconnected（退避挂起）态同样触发', () => {
    const retry = vi.fn()
    attachWakeRecovery({ isFailed: () => false, isDisconnected: () => true, retry })
    fireVisibility('visible')
    fireOnline()
    expect(retry).toHaveBeenCalledTimes(2)
  })

  it('健康会话唤醒零动作；状态翻转后下一次唤醒即时跟随（现场读判定）', () => {
    const failed = ref(false)
    const retry = vi.fn()
    attachWakeRecovery({ isFailed: () => failed.value, isDisconnected: () => false, retry })
    fireVisibility('visible')
    fireOnline()
    expect(retry).not.toHaveBeenCalled()
    failed.value = true
    fireVisibility('visible')
    expect(retry).toHaveBeenCalledTimes(1)
  })

  it('hidden 唤醒不触发；online 唤醒不查可见性（对齐 base 通道语义）', () => {
    const retry = vi.fn()
    attachWakeRecovery({ isFailed: () => true, isDisconnected: () => true, retry })
    fireVisibility('hidden')
    expect(retry).not.toHaveBeenCalled()
    fireOnline()
    expect(retry).toHaveBeenCalledTimes(1)
  })

  it('detach 后不再响应唤醒（dispose 生命周期）', () => {
    const retry = vi.fn()
    const detach = attachWakeRecovery({ isFailed: () => true, isDisconnected: () => true, retry })
    detach()
    fireVisibility('visible')
    fireOnline()
    expect(retry).not.toHaveBeenCalled()
  })
})
