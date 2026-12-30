import { describe, it, expect } from 'vitest'
import { suggestNoteTitle } from '@/utils/noteTitle'

// 笔记标题建议（P-20261107-5「快捷键保存命名」）：未命名笔记 Ctrl+S 时以正文
// 首行预填命名框——纯函数分支表。
describe('suggestNoteTitle', () => {
  it('取首个非空行', () => {
    expect(suggestNoteTitle('\n\n  \n部署手册要点\n第二行')).toBe('部署手册要点')
  })

  it('剥 markdown 行首前缀（标题/引用/列表/任务列表/有序列表）', () => {
    expect(suggestNoteTitle('# 大标题')).toBe('大标题')
    expect(suggestNoteTitle('### 三级 标题')).toBe('三级 标题')
    expect(suggestNoteTitle('> 引用句')).toBe('引用句')
    expect(suggestNoteTitle('- 无序列表项')).toBe('无序列表项')
    expect(suggestNoteTitle('* 星号列表项')).toBe('星号列表项')
    expect(suggestNoteTitle('- [x] 已完成任务')).toBe('已完成任务')
    expect(suggestNoteTitle('1. 有序列表项')).toBe('有序列表项')
    expect(suggestNoteTitle('2) 另一种有序')).toBe('另一种有序')
  })

  it('剥行内强调标记与空白折叠', () => {
    expect(suggestNoteTitle('**加粗** 标题')).toBe('加粗 标题')
    expect(suggestNoteTitle('多   个   空白')).toBe('多 个 空白')
  })

  it('整行是标记/空白 → 空串（回退「无标题笔记」占位）', () => {
    expect(suggestNoteTitle('')).toBe('')
    expect(suggestNoteTitle('###\n\n   \n')).toBe('')
    expect(suggestNoteTitle('#\n> \n- \n')).toBe('')
  })

  it('按码点截断 ≤50（增补平面 emoji 不截出半边）', () => {
    const long = '一'.repeat(60)
    expect(Array.from(suggestNoteTitle(long))).toHaveLength(50)
    // 50 个 emoji（每码点 4 字节）= 200 字节，恰在服务端 200 字节上限内
    const emojis = '🦄'.repeat(60)
    const got = suggestNoteTitle(emojis)
    expect(Array.from(got)).toHaveLength(50)
    expect(Buffer.byteLength(got, 'utf8')).toBeLessThanOrEqual(200)
  })

  it('换行族全兼容（CRLF/CR/LF）', () => {
    expect(suggestNoteTitle('首行\r\n第二行')).toBe('首行')
    expect(suggestNoteTitle('首行\r第二行')).toBe('首行')
  })
})

// ── displayNoteTitle（P-20261210-1 展示收口单一出口）：空标题篇「无标题笔记 N」
// ——序号是数据非文案，两语同构拼接；seq 0/缺省不带尾号；有标题直出不掺缀 ──
import { displayNoteTitle } from '@/utils/noteTitle'

describe('displayNoteTitle', () => {
  // 双语同构 t 替身：key 直译两语占位词（zh/en 键面一致性由 locales 结构测试守）
  const tZh = (key: string) => (key === 'notes.panel.untitled' ? '无标题笔记' : `#${key}#`)
  const tEn = (key: string) => (key === 'notes.panel.untitled' ? 'Untitled note' : `#${key}#`)

  it('标题非空直出（不掺序号缀）', () => {
    expect(displayNoteTitle({ title: '部署手册', untitledSeq: 3 }, tZh)).toBe('部署手册')
    expect(displayNoteTitle({ title: '部署手册' }, tEn)).toBe('部署手册')
  })

  it('空标题 + seq>0：占位词 + 空格 + 序号（zh/en 两语同构）', () => {
    expect(displayNoteTitle({ title: '', untitledSeq: 3 }, tZh)).toBe('无标题笔记 3')
    expect(displayNoteTitle({ title: '', untitledSeq: 1 }, tEn)).toBe('Untitled note 1')
  })

  it('空标题 + seq 0/缺省：纯占位词不带尾号（存量旧数据/旧服务端回落现状）', () => {
    expect(displayNoteTitle({ title: '', untitledSeq: 0 }, tZh)).toBe('无标题笔记')
    expect(displayNoteTitle({ title: '' }, tEn)).toBe('Untitled note')
    expect(displayNoteTitle({ title: '' }, tZh)).toBe('无标题笔记')
  })

  it('空库占位篇（id=default 无服务端实体）：纯占位词，无缀号', () => {
    expect(displayNoteTitle({ title: '', untitledSeq: undefined }, tZh)).toBe('无标题笔记')
  })
})
