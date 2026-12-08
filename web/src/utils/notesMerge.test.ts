import { describe, it, expect } from 'vitest'
import { mergeNoteConflict } from './notesMerge'

/**
 * 严格尾追加三方合并纯函数矩阵（P-20261205-2）：评审核出的四类输入（base 带尾随
 * 空行 / 空 base / 祖先陈旧 / 双窗同点续写）+ 尾随空白族 + 用户清空 + 不可合并族
 * （外部删除/替换/中段插入）+ CJK 与 CRLF 口径。引擎装配面（409 第三判、held 暂缓、
 * toast）在 useNotesMulti.saveLane.test.ts。
 */

/** 引擎侧实参形态：候选祖先 = [基准祖先正文, ...未确认发送环各发]（发送序） */
const anc = (...xs: string[]) => xs

describe('mergeNoteConflict 四类核心输入', () => {
  it('① base 带尾随空行：trimEnd 归一后仍命中，插入段保留分节空行', () => {
    // base "abc\n\n" 尾随空行被 trimEnd 归一；agent 节自带 "\n\n" 前导——原样保留
    expect(mergeNoteConflict(anc('abc\n\n'), 'abc\n\n## 结论节', 'abc 我的续写'))
      .toBe('abc 我的续写\n\n## 结论节')
  })

  it('② 空 base（空库首写）：双方各自从零写，合并为本地在前、外部在后', () => {
    expect(mergeNoteConflict(anc(''), '## 节', '草稿')).toBe('草稿\n\n## 节')
    expect(mergeNoteConflict(anc(''), '', '草稿')).toBeNull() // server 仍空：插入段无实文
  })

  it('③ 祖先陈旧（未确认发送是 server 前缀）：取最长前缀为祖先，本地文字不重复', () => {
    // base=abc；本窗实发 abcd（响应丢失、服务端已落盘）；agent 在 abcd 上追加节。
    // 以 abc 为祖先会把 abcd 再带回一次（abcdd 形重复）——最长前缀 abcd 排除之
    expect(mergeNoteConflict(anc('abc', 'abcd'), 'abcd\n\n## 节', 'abcd 我的续写'))
      .toBe('abcd 我的续写\n\n## 节')
  })

  it('④ 双窗同点续写：结果确定——本地行在前、外部行在后，两路文字各占其行零粘连', () => {
    expect(mergeNoteConflict(anc('Hello\n'), 'Hello\nthere', 'Hello\nworld'))
      .toBe('Hello\nworld\n\nthere')
  })
})

describe('尾随空白族（不粘连不吞空白）', () => {
  const ins = '追加节'

  it('local "foo "（尾随空格）：一字不动，空格保留', () => {
    expect(mergeNoteConflict(anc('base'), 'base' + ins, 'foo ')).toBe('foo \n\n追加节')
  })

  it('local "foo\\n"（一个尾随换行）：n1+k=2 恰为空行分隔', () => {
    expect(mergeNoteConflict(anc('base'), 'base' + ins, 'foo\n')).toBe('foo\n\n追加节')
  })

  it('local "foo\\n\\n"（两个尾随换行）：不吞换行，k≥1 再补一枚分隔', () => {
    expect(mergeNoteConflict(anc('base'), 'base' + ins, 'foo\n\n')).toBe('foo\n\n\n追加节')
  })

  it('插入段自带前导换行时尽量保留（不与归一下限叠加放大）', () => {
    // ins 自带 1 枚前导换行 → k=1 已保留；n1=0 时下限抬到 2，自带 1 枚被抬满
    expect(mergeNoteConflict(anc('base'), 'base\n节', '正文')).toBe('正文\n\n节')
    expect(mergeNoteConflict(anc('base'), 'base\n\n节', '正文\n')).toBe('正文\n\n\n节')
    // n1=2 已满足空行分隔、k≥1 保留 ins 自带 1 枚 → 合计 3
    expect(mergeNoteConflict(anc('base'), 'base\n节', '正文\n\n')).toBe('正文\n\n\n节')
  })
})

describe('local 为空（用户清空正文的意图不回滚）', () => {
  it('base 非空、用户清空、外部纯追加：只带回外部追加节（去前导换行防篇首空行）', () => {
    expect(mergeNoteConflict(anc('base'), 'base\n\n## 节', '')).toBe('## 节')
  })

  it('外部追加节本身无前导换行：原样带回', () => {
    expect(mergeNoteConflict(anc('base'), 'base节', '')).toBe('节')
  })
})

describe('不可合并族 → null（宁可问不瞎合）', () => {
  it('外部删除（server 是祖先的截短）', () => {
    expect(mergeNoteConflict(anc('hello world'), 'hello', 'hello world !')).toBeNull()
  })

  it('外部整体替换（server 与祖先无前缀关系）', () => {
    expect(mergeNoteConflict(anc('abc'), 'xyz', 'abc 本地续写')).toBeNull()
    // 空串祖先不作兜底：候选全数未命中即 null
    expect(mergeNoteConflict(anc('abc'), 'xyz', '')).toBeNull()
  })

  it('外部中段插入（替换祖先尾部一节的形态）', () => {
    expect(mergeNoteConflict(anc('helloworld'), 'hello world', 'helloworld!')).toBeNull()
  })

  it('外部只追加空白/换行（无实文可带回）', () => {
    expect(mergeNoteConflict(anc('abc'), 'abc\n\n\n', 'abc 续写')).toBeNull()
    expect(mergeNoteConflict(anc('abc'), 'abc\n\n', '')).toBeNull()
  })

  it('候选全空且 server 非空（祖先面缺失）：无凭据不放宽', () => {
    expect(mergeNoteConflict(anc(), 'anything', 'local')).toBeNull()
  })
})

describe('CJK 与 CRLF 口径', () => {
  it('CJK 正文追加：分节空行语义不变', () => {
    expect(mergeNoteConflict(anc('你好'), '你好\n\n## 结论', '你好再见'))
      .toBe('你好再见\n\n## 结论')
  })

  it('CRLF 前导换行同计一枚（\\r\\n 不重复计数）', () => {
    // ins 自带 "\r\n\r\n" = 2 枚换行 → k=2 归一为 \n；CRLF 分节语义保真
    expect(mergeNoteConflict(anc('base'), 'base\r\n\r\n节', '正文')).toBe('正文\n\n节')
  })

  it('CRLF 尾随换行同计一枚（n1 口径一致）', () => {
    expect(mergeNoteConflict(anc('base'), 'base节', 'foo\r\n')).toBe('foo\r\n\n节')
  })
})
