// filePreviewBase 单测（P-20261213-2）：docx 载荷媒体基座占位符的代入契约。
// token 字面量镜像 Go 侧 server/filepreview/mediabase.go MediaBaseToken（两侧
// 测试各钉一头、注释互指——此处钉 TS 镜像字面量与替换语义，Go 侧钉服务端
// 落字形态）。远程用例末尾 setInstanceContext(null, false) 复位（模块级注
// 入口，directDownload.test 同款测试形态）。
import { afterEach, describe, expect, it } from 'vitest'
import { FILE_PREVIEW_MEDIA_BASE_TOKEN, resolveFilePreviewBase } from './filePreviewBase'
import { setInstanceContext } from '../api/http'
import { instanceApiBase } from './directDownload'

const TOKEN = FILE_PREVIEW_MEDIA_BASE_TOKEN

afterEach(() => {
  setInstanceContext(null, false)
})

describe('resolveFilePreviewBase（docx 载荷媒体基座代入）', () => {
  it('token 字面量与 Go 侧契约同形（跨语言钉头）', () => {
    expect(TOKEN).toBe('__filepreview_media_base__')
    expect(TOKEN).toMatch(/^[a-z_]+$/)
  })

  it('本机实例：token 替换为 /api 基座（替换后与旧绝对路径形态等价）', () => {
    setInstanceContext(null, false)
    const base = instanceApiBase()
    const html = `<img src="${TOKEN}/projects/p1/file/media?path=a.docx&amp;m=word%2Fmedia%2Fphoto.png">`
    expect(resolveFilePreviewBase(html, base)).toBe(
      '<img src="/api/projects/p1/file/media?path=a.docx&amp;m=word%2Fmedia%2Fphoto.png">',
    )
  })

  it('远程实例：token 替换为 /proxy/<id>/api 基座（载荷回当前实例）', () => {
    setInstanceContext('inst-abc', true)
    const base = instanceApiBase()
    expect(base).toBe('/proxy/inst-abc/api')
    const html = `<a href="${TOKEN}/projects/p1/file/embed?path=a.docx&amp;e=word%2Fembeddings%2Fx.html&amp;ui=1">`
    expect(resolveFilePreviewBase(html, base)).toBe(
      '<a href="/proxy/inst-abc/api/projects/p1/file/embed?path=a.docx&amp;e=word%2Fembeddings%2Fx.html&amp;ui=1">',
    )
  })

  it('无 token 时原样返回（csv/sheet 载荷与旧远端载荷零扰动）', () => {
    const html = '<table><tr><td>alice</td></tr></table><p>正文</p>'
    expect(resolveFilePreviewBase(html, '/api')).toBe(html)
  })

  it('多处出现全部替换（多图 + 多嵌入链接）', () => {
    const html = [
      `<img src="${TOKEN}/projects/p1/file/media?path=a.docx&amp;m=m1">`,
      `<img src="${TOKEN}/projects/p1/file/media?path=a.docx&amp;m=m2">`,
      `<a href="${TOKEN}/projects/p1/file/embed?path=a.docx&amp;e=e1&amp;ui=1">`,
    ].join('')
    const out = resolveFilePreviewBase(html, '/api')
    expect(out).not.toContain(TOKEN)
    expect(out.match(/\/api\/projects\/p1\/file\/(media|embed)/g)).toHaveLength(3)
  })

  it('文本节点中的同串同样被替换且结果受控（无害前提 = 替换值受控）', () => {
    // docx 正文来自不可信文档内容：token 出现在文本节点也会被全量替换——
    // 无害的充分条件是 base 恒为受控的 /api 或 /proxy/<uuid>/api（实例 ID
    // 服务端 uuid 生成），进文本节点无需二次转义（见 resolveFilePreviewBase 注）
    const html = `<p>正文提到 ${TOKEN} 字样</p><img src="${TOKEN}/projects/p1/file/media?path=a">`
    const out = resolveFilePreviewBase(html, '/api')
    expect(out).toBe('<p>正文提到 /api 字样</p><img src="/api/projects/p1/file/media?path=a">')
    expect(out).not.toContain(TOKEN)
  })
})
