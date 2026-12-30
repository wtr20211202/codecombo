import { expect, it } from 'vitest'
import { fixedRowRange } from '@/composables/useFixedRows'

it('十万行列表仅渲染可见行和缓冲区，过滤后钳制旧位置', () => {
  for (const row of [22, 26]) {
    expect(fixedRowRange(100000, row, row * 50000 + 1, row * 10)).toEqual({ start: 49990, end: 50021 })
    expect(fixedRowRange(100000, row, row * 100000, row * 10)).toEqual({ start: 99980, end: 100000 })
    expect(fixedRowRange(3, row, row * 50000, row * 10)).toEqual({ start: 0, end: 3 })
    expect(fixedRowRange(0, row, 0, row * 10)).toEqual({ start: 0, end: 0 })
  }
})
