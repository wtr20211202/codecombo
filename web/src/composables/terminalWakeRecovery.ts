// 终端会话唤醒恢复（P-20261203-3）：长放置（浏览器 tab 隐藏/冻结/整机睡眠）
// 期间终端 WS 死亡、指数退避可能已耗尽——failed 态此前只有 window focus 一条
// 自愈路（部分浏览器同窗口切回 tab 不派发 focus，「后端不可用」浮层永久滞留），
// disconnected 态要等满当前退避定时器才动。本模块把「visibilitychange→visible
// 与 network online 到来时立即重连」的接线收口成独立小工厂，对齐
// useWebSocketBase.handleRecovery 的既有语义（项目/通知常驻通道的唤醒恢复
// 惯例，终端自管 WS 循环此前缺位）。纯函数判定 + 接线工厂分离，判定可单测
// 钉语义、接线可在 jsdom 用 spy 验证挂载/触发/摘除全周期。

/** 唤醒恢复判定：仅「页面可见 + 会话处于 failed（重连预算耗尽）或
 * disconnected（退避挂起/1009 长退避）」两态触发——hidden 派发不动作（唤醒
 * 语义=回到可见），健康连接不动作（retry→reconnect 自带 OPEN 守卫，这里前置
 * 判定防无谓状态翻转） */
export function shouldWakeRecover(failed: boolean, disconnected: boolean, visibility: string): boolean {
  return visibility === 'visible' && (failed || disconnected)
}

export interface WakeRecoveryOptions {
  /** 会话是否处于 failed（重连预算耗尽）态 */
  isFailed: () => boolean
  /** 会话是否处于 disconnected（退避挂起/长退避）态 */
  isDisconnected: () => boolean
  /** 立即重连收口（useTerminalSession.retry：清浮层态 + 取消挂起定时器 +
   * reconnect——reconnect 自带 OPEN 守卫，重复唤醒幂等） */
  retry: () => void
}

/**
 * 挂载唤醒恢复监听：document visibilitychange（仅 visible）+ window online。
 * 返回 detach 函数（dispose 时调用，与 onWindowFocusRetry 同生命周期惯例）。
 * 每次唤醒现场读判定——failed/disconnected 切换即时生效，无需重挂监听
 */
export function attachWakeRecovery(opts: WakeRecoveryOptions): () => void {
  function onVisibleWake(): void {
    if (shouldWakeRecover(opts.isFailed(), opts.isDisconnected(), document.visibilityState)) opts.retry()
  }
  function onOnlineWake(): void {
    if (opts.isFailed() || opts.isDisconnected()) opts.retry()
  }
  document.addEventListener('visibilitychange', onVisibleWake)
  window.addEventListener('online', onOnlineWake)
  return () => {
    document.removeEventListener('visibilitychange', onVisibleWake)
    window.removeEventListener('online', onOnlineWake)
  }
}
