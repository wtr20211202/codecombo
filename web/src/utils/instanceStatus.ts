import type { Instance } from '../stores/instance'
import i18n from '../i18n'

// 实例展示辅助：指示器首字母 / 状态点颜色 / 副行 host
// 层位说明：纯展示辅助函数（无组件/无 DOM），原驻 components/instance/ 旁位；
// P-20261218-1 起 http.ts（api 层）也要取实例展示名，而 import 分层门禁
// check-import-boundaries 禁 api→components（含动态 import），故整族迁 utils
//（api→utils 合法，utils→stores 仅 type import 无运行时边）——单一出口不拆分不复制

export function getInstanceInitial(inst: Instance): string {
  if (inst.isLocal) {
    const local = i18n.global.t('instance.local')
    return local.slice(0, 1).toUpperCase()
  }
  return inst.name.slice(0, 1).toUpperCase()
}

// 展示名：本机显示本地化文案，远程显示名称
export function getInstanceDisplayName(inst: Instance): string {
  return inst.isLocal ? i18n.global.t('instance.local') : inst.name
}

// 状态点颜色：本机蓝 / 在线绿 / 离线灰 / 未知黄 / 非本应用红（CSS 变量四主题齐全）
export function getInstanceDotColor(inst: Instance): string {
  if (inst.isLocal) return 'var(--instance-local)'
  if (inst.status === 'online') return 'var(--instance-online)'
  if (inst.status === 'offline') return 'var(--instance-offline)'
  if (inst.status === 'invalid') return 'var(--accent-red)'
  return 'var(--instance-unknown)'
}

// 副行展示的 host:port——远程实例去掉协议前缀，本机用当前页面地址
export function getInstanceHost(inst: Instance): string {
  if (inst.isLocal) return window.location.host
  try {
    return new URL(inst.url).host
  } catch {
    return inst.url
  }
}
