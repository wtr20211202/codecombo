/**
 * 项目文件预览端点 URL 组装（P-20261119-4 S3 前端面；P-20261213-1 起改随当前实例）。
 *
 * 与 S2 六端点一一对应（api/files/preview.go）：raw/pdf-image-av 字节面、
 * rel/<路径> 通配回源（htmlview <base href> 的落点，query 型做不了 base）、
 * htmlview 沙箱预览（scripts=1 opt-in 红线同分享侧：只加 allow-scripts，
 * 绝不 allow-same-origin）、media/embed（docx 渲染产物内已自带，本模块
 * 不重复组装）、download（「原文件」态信息卡的下载出口，复用既有直链）。
 * 浏览器同源导航自动携带锁令牌 cookie，无需额外凭据参数。
 *
 * 远程项目必须落代理路径（P-20261213-1）：对端项目另行注册项目 ID（sync/env.go），
 * 裸写 /api 在远程上下文里打到本机实例必然 404——预览载荷、沙箱 iframe、
 * 媒体 src、下载出口全部失联。四函数统一经 instanceApiBase() 构造（与
 * directDownload 直链族同一落字点，不并存两套实现）；本机上下文返回值逐字不变。
 * 效果边界：html 沙箱 iframe 的相对子资源与 docx 内嵌媒体/嵌入对象由服务端
 * filePreviewMediaBase（api/files/preview.go）拼成 /api 绝对路径，纯前端构造器
 * 覆盖不到，远程上下文下仍打本机（修复需服务端感知代理前缀，另案由用户定）。
 */
import { instanceApiBase, fileDownloadUrl } from './directDownload'

function enc(p: string): string {
  return encodeURIComponent(p)
}

/** 字节内联端点（<img>/<video>/<audio>/<iframe pdf> 的 src） */
export function fileRawURL(projectId: string, path: string): string {
  return `${instanceApiBase()}/projects/${enc(projectId)}/file/raw?path=${enc(path)}`
}

/** html 沙箱预览（scriptsOn opt-in 时带 ?scripts=1——响应 CSP 与 iframe
 *  sandbox 两层同步放开且都绝不含 allow-same-origin） */
export function fileHtmlViewURL(projectId: string, path: string, scriptsOn: boolean): string {
  return `${instanceApiBase()}/projects/${enc(projectId)}/file/htmlview?path=${enc(path)}${scriptsOn ? '&scripts=1' : ''}`
}

/** 渲染类 payload + 元数据（GET，axios 消费） */
export function filePreviewURL(projectId: string, path: string): string {
  return `${instanceApiBase()}/projects/${enc(projectId)}/file/preview?path=${enc(path)}`
}

/** 下载直链（「原文件」态信息卡出口；服务端恒 attachment 语义）。
 *  与 directDownload.fileDownloadUrl 同一端点同一构造——薄委托收口，禁两套实现 */
export function fileDownloadURL(projectId: string, path: string): string {
  return fileDownloadUrl(projectId, path)
}
