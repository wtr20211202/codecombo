import { describe, expect, it } from 'vitest'
import { moveAt, moveBefore, normalizeRootOrder } from './remoteTreeOrder'

// 远程管理主机树排序纯函数伴随单测（P-20261216-1）：全分支覆盖——
// moveAt 上下移/越界原表；moveBefore 置前/自落原表/尾部追加/搬入插入；
// normalizeRootOrder 稀疏表归一（已收录按序在前+未收录自然序补尾+去重去失效）。
describe('moveAt（上下移）', () => {
  it('中部上移/下移各移一位，返回新表不动原表', () => {
    const src = ['a', 'b', 'c']
    expect(moveAt(src, 1, -1)).toEqual(['b', 'a', 'c'])
    expect(moveAt(src, 1, 1)).toEqual(['a', 'c', 'b'])
    expect(src).toEqual(['a', 'b', 'c'])
  })

  it('越界返回原表（端点上下移）', () => {
    const src = ['a', 'b', 'c']
    expect(moveAt(src, 0, -1)).toBe(src)
    expect(moveAt(src, 2, 1)).toBe(src)
    expect(moveAt(src, -1, 1)).toBe(src)
    expect(moveAt(src, 3, -1)).toBe(src)
  })

  it('泛型表可用（分组对象序同出口）', () => {
    const groups = [{ id: 'g1' }, { id: 'g2' }, { id: 'g3' }]
    expect(moveAt(groups, 2, -1)).toEqual([{ id: 'g1' }, { id: 'g3' }, { id: 'g2' }])
  })
})

describe('moveBefore（拖拽置前）', () => {
  it('同容器重排：移到目标之前', () => {
    expect(moveBefore(['a', 'b', 'c'], 'c', 'a')).toEqual(['c', 'a', 'b'])
    expect(moveBefore(['a', 'b', 'c'], 'a', 'c')).toEqual(['b', 'a', 'c'])
  })

  it('自落（同 id）返回原表', () => {
    const src = ['a', 'b', 'c']
    expect(moveBefore(src, 'b', 'b')).toBe(src)
  })

  it('target null / 目标不在表内 = 尾部追加', () => {
    expect(moveBefore(['a', 'b'], 'a', null)).toEqual(['b', 'a'])
    expect(moveBefore(['a', 'b'], 'a', 'zzz')).toEqual(['b', 'a'])
  })

  it('movingId 不在表内 = 插入目标之前（跨容器搬入形态）', () => {
    expect(moveBefore(['a', 'b'], 'x', 'b')).toEqual(['a', 'x', 'b'])
  })
})

describe('normalizeRootOrder（稀疏表归一）', () => {
  it('已收录按序在前，未收录自然序补尾', () => {
    expect(normalizeRootOrder(['c', 'a'], ['a', 'b', 'c'])).toEqual(['c', 'a', 'b'])
    expect(normalizeRootOrder([], ['b', 'a'])).toEqual(['b', 'a'])
  })

  it('order 内失效 id（已删主机/已移组）剔除', () => {
    expect(normalizeRootOrder(['a', 'ghost'], ['a', 'b'])).toEqual(['a', 'b'])
  })

  it('order 内重复 id 去重', () => {
    expect(normalizeRootOrder(['a', 'a', 'b'], ['a', 'b'])).toEqual(['a', 'b'])
  })

  it('allIds 为空 = 空表（残留 rootOrder 不腐蚀）', () => {
    expect(normalizeRootOrder(['a'], [])).toEqual([])
  })
})
