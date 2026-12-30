// notesSaveUrl 真实函数测试（P-20261213-1）：beforeunload keepalive 直发的
// 单篇保存端点前缀随当前实例——本机 /api 原样；远程上下文必须落代理路径
//（对端笔记库的 noteId 在本机不存在，裸写 /api 尾笔静默落错实例）。
// useNotesMulti.test.ts:479 的同形断言打在 client barrel 的 mock 桩上（钉
// 本机线格式），真实实现的两态在这里收口。
import { afterEach, describe, expect, it } from 'vitest'
import { notesSaveUrl } from '@/api/domains/notes'
import { setInstanceContext } from '@/api/http'

afterEach(() => {
  setInstanceContext(null, false)
})

describe('notesSaveUrl（关页保存端点前缀随当前实例）', () => {
  it('本机上下文：/api/notes/<id> 逐字原样', () => {
    setInstanceContext(null, false)
    expect(notesSaveUrl('abc')).toBe('/api/notes/abc')
    setInstanceContext('local', false)
    expect(notesSaveUrl('abc')).toBe('/api/notes/abc')
  })

  it('远程上下文：落 /proxy/<id>/api/notes/<id>（尾笔落当前实例）', () => {
    setInstanceContext('inst-5', true)
    expect(notesSaveUrl('abc')).toBe('/proxy/inst-5/api/notes/abc')
  })

  it('远程标记但缺实例 id：回落 /api（不可构造代理 URL，同 axios 拦截器守卫）', () => {
    setInstanceContext(null, true)
    expect(notesSaveUrl('abc')).toBe('/api/notes/abc')
  })
})
