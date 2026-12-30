// filePreviewURL 单测（P-20261119-4 S3；P-20261213-1 起四函数随当前实例）：
// 统一双视图各字节面 URL 的组装与编码契约。端点词表与 server/api/files/preview.go
// 六端点一一对应——前端只有这一处落字点，路径里的空格/CJK/`&` 必须被
// encodeURIComponent 吃掉（裸拼会让 path 截断成另一个文件，属越权面）。
// 实例上下文：本机返回 /api 原样；远程上下文四函数必须落 /proxy/<id>/api
//（对端项目另行注册项目 ID，裸写 /api 打到本机必 404）。效果边界：html 沙箱
// 的相对子资源与 docx 内嵌媒体由服务端 filePreviewMediaBase（preview.go）拼
// /api 绝对路径，本构造器覆盖不到——远程下仍打本机，属服务端另案。
import { afterEach, describe, expect, it } from 'vitest'
import {
  fileDownloadURL,
  fileHtmlViewURL,
  filePreviewURL,
  fileRawURL,
} from './filePreviewURL'
import { setInstanceContext } from '../api/http'

const PROJ = 'proj-1'
const PATH = 'docs/我的 报告&v2.docx'

// setInstanceContext 是模块级注入口（directDownload.test.ts 同款测试形态）
afterEach(() => {
  setInstanceContext(null, false)
})

describe('filePreviewURL 族（projectId/path 编码）', () => {
  it('raw：字节内联端点 + 编码后的 path', () => {
    expect(fileRawURL(PROJ, 'a/b.png')).toBe('/api/projects/proj-1/file/raw?path=a%2Fb.png')
  })

  it('path 含空格/CJK/& 时编码为单参不截断', () => {
    const url = fileRawURL(PROJ, PATH)
    expect(url).toContain(`path=${encodeURIComponent(PATH)}`)
    expect(url).not.toContain(' ')
    // & 被编码 → 只有 path 一个查询键（裸拼会多出 v2.docx 伪键）
    expect(url.split('&')).toHaveLength(1)
  })

  it('htmlview：默认不带 scripts=1，opt-in 时带', () => {
    const base = fileHtmlViewURL(PROJ, 'page.html', false)
    expect(base).toBe('/api/projects/proj-1/file/htmlview?path=page.html')
    expect(base).not.toContain('scripts=1')
    expect(fileHtmlViewURL(PROJ, 'page.html', true)).toBe(
      '/api/projects/proj-1/file/htmlview?path=page.html&scripts=1',
    )
  })

  it('preview：渲染元数据/payload 端点', () => {
    expect(filePreviewURL(PROJ, 'a.csv')).toBe('/api/projects/proj-1/file/preview?path=a.csv')
  })

  it('download：薄委托 directDownload.fileDownloadUrl（同一端点同一构造）', () => {
    expect(fileDownloadURL(PROJ, 'a.pdf')).toBe('/api/projects/proj-1/file/download?path=a.pdf')
  })

  it('projectId 同样编码（不信任上游形态）', () => {
    expect(fileRawURL('p 1&x', 'a')).toBe('/api/projects/p%201%26x/file/raw?path=a')
  })
})

describe('filePreviewURL 族（远程上下文落代理路径，P-20261213-1）', () => {
  it('四函数统一落 /proxy/<id>/api/…（与 directDownload 直链族同基座）', () => {
    setInstanceContext('inst-7', true)
    expect(fileRawURL(PROJ, 'a/b.png')).toBe('/proxy/inst-7/api/projects/proj-1/file/raw?path=a%2Fb.png')
    expect(filePreviewURL(PROJ, 'a.csv')).toBe('/proxy/inst-7/api/projects/proj-1/file/preview?path=a.csv')
    expect(fileHtmlViewURL(PROJ, 'page.html', true)).toBe(
      '/proxy/inst-7/api/projects/proj-1/file/htmlview?path=page.html&scripts=1',
    )
    expect(fileDownloadURL(PROJ, 'a.pdf')).toBe('/proxy/inst-7/api/projects/proj-1/file/download?path=a.pdf')
  })

  it('编码契约在远程形态下不变（path/projectId 照样转义）', () => {
    setInstanceContext('inst-7', true)
    const url = fileRawURL(PROJ, PATH)
    expect(url).toContain(`path=${encodeURIComponent(PATH)}`)
    expect(url.split('&')).toHaveLength(1)
    expect(fileDownloadURL('p 1&x', 'a')).toBe('/proxy/inst-7/api/projects/p%201%26x/file/download?path=a')
  })

  it('远程标记但缺实例 id：回落 /api（不可构造代理 URL，同 axios 拦截器守卫）', () => {
    setInstanceContext(null, true)
    expect(filePreviewURL(PROJ, 'a.csv')).toBe('/api/projects/proj-1/file/preview?path=a.csv')
  })
})
