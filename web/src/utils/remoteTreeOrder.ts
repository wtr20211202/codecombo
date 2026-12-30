/**
 * 远程管理主机树排序纯函数（P-20261216-1）：目录分组上下移/分组头拖拽、
 * 组内主机上下移、根级主机拖拽排序（uiState.remoteConsole.rootOrder 有序表）
 * 的列表语义。语义照 agentTerminal.projectOrder 先例（uiState.ts 注释）：
 * 有序表 + 未收录按自然序排尾；分组结构含顺序已持久化在 uiState.remoteConsole.groups
 * （数组本身有序），rootOrder 只管根级主机序。
 * 持久化拼装在宿主 RemoteHostList（prop/emit 通道）→ RemoteConsoleView.persistState
 * → uiState.saveRemoteConsoleState；此处只管纯表变换（utils/remotePathMemory 伴随
 * 单测同构先例）。
 */

/** 主机卡拖拽自报 MIME：dragover/drop 判源类型用（dataTransfer 内容只在 drop
 *  可读，types 在 dragover 即可读）——组源拖拽不认主机落点、主机源不认组头落点，
 *  各落点按 MIME 精确认领，互不误吞 */
export const REMOTE_HOST_DND_MIME = 'application/x-sc-remote-host'

/** 分组头拖拽自报 MIME（组不进组：组源只在组头间排序） */
export const REMOTE_GROUP_DND_MIME = 'application/x-sc-remote-group'

/** 上下移：把 index 位置元素移动 delta（±1）位，返回新表；越界返回原表
 * （调用方据此不落盘——端点处菜单项同时被 disabled，双保险） */
export function moveAt<T>(list: T[], index: number, delta: number): T[] {
  const to = index + delta
  if (index < 0 || index >= list.length || to < 0 || to >= list.length) return list
  const next = [...list]
  const [moved] = next.splice(index, 1)
  if (moved === undefined) return list
  next.splice(to, 0, moved)
  return next
}

/** 拖拽置前：把 movingId 移到 targetId 之前，返回新表；自落（同 id）返回原表；
 * targetId 为 null 或不在表内 = 尾部追加（同容器重排/跨容器落位共用出口）；
 * movingId 不在表内 = 按「插入目标之前」语义插入（跨容器搬入即此形态） */
export function moveBefore(list: string[], movingId: string, targetId: string | null): string[] {
  if (movingId === targetId) return list
  const rest = list.filter(id => id !== movingId)
  const at = targetId === null ? -1 : rest.indexOf(targetId)
  if (at < 0) return [...rest, movingId]
  return [...rest.slice(0, at), movingId, ...rest.slice(at)]
}

/**
 * 稀疏序归一：order 中已收录且仍存在的 id 按其序在前，allIds 中未被收录的按
 * 自然序（allIds 顺序）补尾；order 内重复/失效 id 剔除。根级主机首次排序操作前
 * 调用并把归一结果写回（读端 filter 兜底之外的写端正名化——rootOrder 残留
 * 删除主机/已移组的 id 由本函数在下次操作时收口）。
 */
export function normalizeRootOrder(order: string[], allIds: string[]): string[] {
  const known = new Set(allIds)
  const seen = new Set<string>()
  const head: string[] = []
  for (const id of order) {
    if (known.has(id) && !seen.has(id)) {
      head.push(id)
      seen.add(id)
    }
  }
  const tail = allIds.filter(id => !seen.has(id))
  return [...head, ...tail]
}
