/**
 * 布局恢复存在性核实（P-20261213-1 定向修复）：uiState editor 打开清单
 * （主组 openFiles + 分屏组 splitFiles）可能残留已删除文件——恢复链逐路径
 * 盲开每个缺失项打 file-policy + file 两个 404（合并闸 instance-switch-
 * regression 零 API 错误不变式红）。本模块把「恒 200 批量存在性端点核实」
 * 收口为独立纯接线（useLayoutBootstrap 的 filterExistingFiles dep 实现）：
 * 项目维度守卫与远程伪路径分流在此，bootstrap 侧只做剔除与落盘编排。
 */
import { projectApi } from '../api/client'
import { isRemoteEditorPath } from '../utils/remoteEditorPath'

/** 单次核实批量上限：与服务端 filesExistsMaxPaths（1000，超限 400）对齐——
 *  客户端先截尾可保超限清单仍走通核实（截尾部分未核实原样保留），不吃 400
 *  的「全量保守」降级 */
export const LAYOUT_EXISTS_PROBE_MAX = 1000

export function createLayoutFileFilter(deps: {
  currentProjectId: () => string
  currentProject: () => { valid?: boolean } | undefined
}): (paths: string[]) => Promise<string[]> {
  return async (paths) => {
    const projectId = deps.currentProjectId()
    if (!projectId) return paths
    // 项目维度守卫与草稿对账（reconcileStaleDrafts）同款：项目路径失效
    //（valid=false，目录被删/搬家未重定位）时整段跳过原样保留——项目不可达
    // ≠ 文件被删，此时整盘 stat 全失败，照单全剔等于借恢复清空布局
    const proj = deps.currentProject()
    if (!proj || proj.valid === false) return paths
    // 远程伪路径（remote:host:path）不属项目盘面：跳过核实原样保留（其打开链
    // 自带 silent 降级横幅）；diff:/untitled:// 等伪键非真实项目路径照常送核实
    //（盘面必不存在 → 剔除——打开链对伪键本就必然 404）
    const probe = paths.filter(p => !isRemoteEditorPath(p)).slice(0, LAYOUT_EXISTS_PROBE_MAX)
    if (probe.length === 0) return paths
    try {
      // 拦截器直回 body（AxiosResponse 外壳已剥），泛型与实形不符处按仓内惯例
      // as unknown as 收窄（openfiles/core loadRemoteInto 同款）
      const res = await projectApi.filesExists(projectId, probe) as unknown as { data?: Record<string, boolean> } | undefined
      const map = res?.data
      if (!map) return paths
      const dead = probe.filter(p => map[p] !== true)
      if (dead.length === 0) return paths
      const deadSet = new Set(dead)
      return paths.filter(p => !deadSet.has(p))
    } catch {
      // 核实失败（含旧版本子实例无此路由的 404）保守返回全量：宁可照旧打开
      // 也绝不因一次核实失败清布局
      return paths
    }
  }
}
