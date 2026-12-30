package filepreview

// MediaBaseToken docx 渲染载荷的媒体/嵌入基座占位符（P-20261213-2）。
//
// 背景：docx 载荷由前端 v-html 渲染进主应用 DOM（FilePreviewView），不是
// 独立文档——相对路径会按应用页面 URL 解析，而载荷里的 img src / 嵌入
// href 又必须落在 media/embed 端点上。代理形态（管理端经
// /proxy/<id>/api/... 转发）下路径前缀被代理剥掉、远端实例看不到，服务端
// 拼不出正确前缀（也不该感知：读 X-Forwarded-* 类请求头会引入可被客户端
// 伪造的输入面）——故服务端只落本占位符，由知道实例上下文的前端按
// instanceApiBase()（/api 或 /proxy/<id>/api）全量代入。
//
// 跨语言契约：web/src/utils/filePreviewBase.ts 镜像同一字面量（两侧测试各
// 钉一头、注释互指）——本值变更须两侧同改。字符集限定 [a-z_]：不与
// url.QueryEscape 产出的查询形态冲突，替换值（受控的 /api 或
// /proxy/<uuid>/api）进属性值与文本节点都无需二次转义。
//
// 无害性前提：docx 正文/alt/嵌入显示名来自不可信文档内容，文本节点里出现
// 同串也会被一并替换——**替换值受控是唯一充分条件**；将来
// instanceApiBase() 返回值字符集放宽须先在前端补 HTML 转义。
const MediaBaseToken = "__filepreview_media_base__"
