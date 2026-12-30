/**
 * docx 渲染载荷的媒体基座占位符代入（P-20261213-2）。
 *
 * 服务端 docx 载荷（/file/preview 的 data.html）里的 img src / 嵌入 href 以
 * FILE_PREVIEW_MEDIA_BASE_TOKEN 占位开头（镜像 server/filepreview/mediabase.go
 * 的 MediaBaseToken 字面量——两侧测试各钉一头、注释互指，token 变更须两侧
 * 同改）：载荷经 v-html 渲染进主应用 DOM（非独立文档），相对路径会按应用
 * 页面 URL 解析；代理前缀只有知道实例上下文的前端能给（服务端不感知
 * /proxy/<id>，也不读 forwarded 类请求头），故由调用方以 instanceApiBase()
 * （/api 或 /proxy/<id>/api）在本函数代入，替换发生在 v-html 渲染之前。
 *
 * 无害性前提（与 mediabase.go 同注）：docx 正文/alt/嵌入显示名来自不可信
 * 文档内容，文本节点里出现同串也会被一并替换——base 取值受控（恒 /api 或
 * /proxy/<uuid>/api，实例 ID 服务端 uuid 生成）是唯一充分条件，进属性值与
 * 文本节点都无需二次转义；将来 instanceApiBase() 返回值字符集放宽须先在
 * 这里补 HTML 转义。
 */

/** 服务端媒体基座占位符（镜像 Go 侧 MediaBaseToken，字符集 [a-z_]） */
export const FILE_PREVIEW_MEDIA_BASE_TOKEN = '__filepreview_media_base__'

/**
 * 把 html 中出现的占位符全量替换为 base（多处出现全部替换）。split/join
 * 字面量分隔实现——零转义心智、无正则元字符风险
 */
export function resolveFilePreviewBase(html: string, base: string): string {
  return html.split(FILE_PREVIEW_MEDIA_BASE_TOKEN).join(base)
}
