import { settingsApi } from '../api/domains/system'
import { instanceFetch } from '../api/instanceFetch'
import { getCurrentInstanceContext } from '../api/http'

/**
 * 服务端路径分隔符：项目/克隆的路径拼接必须按运行服务的 OS，
 * 而非浏览器 OS——远程部署（Windows 浏览器 → Linux 服务）时
 * navigator.platform 会误导出反斜杠导致添加项目失败。
 * 从 settings 接口取 platform（runtime.GOOS）。
 *
 * 按当前实例上下文缓存（P-20261213-1）：/browse 解除本机固定后，远程上下文的
 * 浏览结果来自对端机器、选中拼接也必须用对端的分隔符——恒用本机 platform 会
 * 在「Windows 本机 + Linux 远端」形态拼出 `/home/x\` 混合形态。缓存键
 * `instanceId ?? 'local'`：结果按发起时的实例归档、切实例不串；同实例在途只发
 * 一次；失败不缓存（下次调用重试，对端离线恢复后自愈）。取数通道：本机沿用
 * settingsApi（axios）；远程经 instanceFetch 显式实例通道（/settings 载荷含
 * platform，不受 LOCAL_PREFIXES 固定清单约束）。未取到回落 '/'（Linux 远端是
 * 主要远程场景；「Windows 远端」形态首帧有一次尾分隔符 '/' 的短窗，如实边界）。
 */

// 键 = instanceId（本机上下文恒 'local'：启动态 instanceId 为 null 与显式
// 'local' 归并同键）；值 = 已确认的分隔符。非 reactive：消费方在事件回调里
// 同步取值拼接（selectSuggestion/selectBrowseDir），不进模板渲染面
const seps = new Map<string, string>()
// 同实例在途去重：并发首拼（目录浏览 + 联想同时触发）只发一次 /settings
const inflight = new Map<string, Promise<string>>()

async function fetchServerSep(key: string, instanceId: string | null, isRemote: boolean): Promise<string> {
  try {
    let platform = ''
    if (isRemote && instanceId) {
      const res = await instanceFetch<{ data?: { platform?: unknown } }>(instanceId, 'GET', '/settings')
      platform = String(res?.data?.platform ?? '')
    } else {
      const res: unknown = await settingsApi.get({ silent: true })
      platform = String((res as { data?: { platform?: unknown } })?.data?.platform ?? '')
    }
    const sep = platform.toLowerCase().startsWith('win') ? '\\' : '/'
    seps.set(key, sep)
    return sep
  } catch {
    // 失败不缓存：seps 不写入，下次 serverPathSep() 重新拉取
    return '/'
  }
}

function ensureSep(key: string, instanceId: string | null, isRemote: boolean): Promise<string> {
  const cached = seps.get(key)
  if (cached !== undefined) return Promise.resolve(cached)
  let p = inflight.get(key)
  if (!p) {
    p = fetchServerSep(key, instanceId, isRemote).finally(() => { inflight.delete(key) })
    inflight.set(key, p)
  }
  return p
}

// 同步取值：未拉取到时回退 '/'（Linux 部署是主要远程场景）；
// 组件挂载时先触发一次异步拉取，后续拼接拿到的都是准确值
export function serverPathSep(): string {
  const { instanceId, isRemote } = getCurrentInstanceContext()
  const key = instanceId ?? 'local'
  void ensureSep(key, instanceId, isRemote)
  return seps.get(key) ?? '/'
}
