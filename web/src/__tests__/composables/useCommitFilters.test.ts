import { describe, expect, it, vi, beforeEach } from 'vitest'
import { ref } from 'vue'

// useCommitFilters（P-20261208-1）：作者多选状态 + knownAuthors 候选池生命周期 +
// filterParams 输出（author 数组 = 可重复查询参数 OR 并集）。
// dirLogApi 是 composable 内唯一 API 依赖，mock 掉避免牵入真实 axios 链
vi.mock('@/api/client', () => ({
  dirLogApi: { getLog: vi.fn() },
}))

import { useCommitFilters } from '@/composables/useCommitFilters'

function setup() {
  const loading = ref(false)
  const onCommits = vi.fn()
  const refresh = vi.fn().mockResolvedValue(undefined)
  const filters = useCommitFilters({
    projectId: () => 'p1',
    loading,
    onCommits,
    refresh,
  })
  return { filters, loading, onCommits, refresh }
}

describe('useCommitFilters 作者多选（P-20261208-1）', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('authorFilter 初始为空数组，hasFilter 语义由 length 判定', () => {
    const { filters } = setup()
    expect(filters.authorFilter.value).toEqual([])
  })

  it('filterParams：无选中不带 author 键，多选输出数组', () => {
    const { filters } = setup()
    expect(filters.filterParams()).toEqual({})

    filters.authorFilter.value = ['Alice', 'Bob']
    expect(filters.filterParams().author).toEqual(['Alice', 'Bob'])

    filters.authorFilter.value = []
    const before = filters.filterParams()
    expect('author' in before).toBe(false)
  })

  it('filterParams：时间范围输出 YYYY-MM-DD since/until（与 author 多选共存）', () => {
    const { filters } = setup()
    filters.authorFilter.value = ['Alice']
    // 固定本地时区日期：2026-12-08 当地时间零点
    filters.dateRange.value = [new Date(2026, 11, 8).getTime(), new Date(2026, 11, 9).getTime()]
    const p = filters.filterParams()
    expect(p.author).toEqual(['Alice'])
    expect(p.since).toBe('2026-12-08')
    expect(p.until).toBe('2026-12-09')
  })

  it('absorbAuthors 增量并入不覆盖：重叠行去重、作者池只增不减', () => {
    const { filters } = setup()
    filters.absorbAuthors([{ author: 'Alice' }, { author: 'Bob' }, { author: 'Alice' }])
    expect(filters.knownAuthors.value).toEqual(['Alice', 'Bob'])

    // 第二批（模拟 loadMore）：新作者并入，旧作者不重复
    filters.absorbAuthors([{ author: 'Bob' }, { author: '  Carol  ' }])
    expect(filters.knownAuthors.value).toEqual(['Alice', 'Bob', 'Carol'])
    expect(filters.authorOptions.value).toEqual([
      { label: 'Alice', value: 'Alice' },
      { label: 'Bob', value: 'Bob' },
      { label: 'Carol', value: 'Carol' },
    ])
  })

  it('absorbAuthors 剔空串/空行（--author= 空模式匹配全部，不入池）', () => {
    const { filters } = setup()
    filters.absorbAuthors([{ author: '' }, { author: '   ' }, {} as any, { author: 'Alice' }])
    expect(filters.knownAuthors.value).toEqual(['Alice'])
  })

  it('候选池有上限（AUTHOR_POOL_CAP=500）：超限新作者不再入池且 membership 不胀', () => {
    const { filters } = setup()
    const rows = Array.from({ length: 600 }, (_, i) => ({ author: `author-${i}` }))
    filters.absorbAuthors(rows)
    expect(filters.knownAuthors.value.length).toBe(500)
    expect(filters.knownAuthors.value[0]).toBe('author-0')
    // 超限后继续吸收：池不再增长（重复作者也不重复入）
    filters.absorbAuthors([{ author: 'author-0' }, { author: 'late-author' }])
    expect(filters.knownAuthors.value.length).toBe(500)
  })

  it('resetKnownAuthors 清空池与成员索引（切项目/切分支重建入口）', () => {
    const { filters } = setup()
    filters.absorbAuthors([{ author: 'Alice' }])
    filters.resetKnownAuthors()
    expect(filters.knownAuthors.value).toEqual([])
    // 清空后可重新吸收（成员索引确实清了，不会误判重复）
    filters.absorbAuthors([{ author: 'Alice' }])
    expect(filters.knownAuthors.value).toEqual(['Alice'])
  })
})
