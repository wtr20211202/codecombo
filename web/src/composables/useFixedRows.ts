import { computed, ref, shallowRef, watch, type Ref } from 'vue'
import { useElementSize } from '@vueuse/core'

/** 等高行直接计算偏移，不扫描滚动位置前的条目。 */
export function fixedRowRange(count: number, row: number, top: number, height: number, overscan = 10) {
  const offset = Math.max(0, Math.min(top, count * row - height))
  const start = Math.max(0, Math.floor(offset / row) - overscan)
  const end = Math.min(count, Math.ceil((offset + height) / row) + overscan)
  return { start, end }
}

export function useFixedRows<T>(items: Readonly<Ref<readonly T[]>>, rowHeight: () => number) {
  const viewport = shallowRef<HTMLElement | null>(null)
  const { height } = useElementSize(viewport)
  const top = ref(0)
  function syncScroll() {
    top.value = viewport.value?.scrollTop ?? 0
  }
  function scrollTo(index: number) {
    if (!viewport.value) return
    viewport.value.scrollTop = index * rowHeight()
    syncScroll()
  }
  watch(viewport, syncScroll, { flush: 'post' })
  watch(rowHeight, (_, previous) => scrollTo(Math.floor(top.value / previous)), { flush: 'post' })

  const range = computed(() => fixedRowRange(items.value.length, rowHeight(), top.value, height.value))
  const start = computed(() => range.value.start)
  const end = computed(() => range.value.end)
  const list = computed(() => {
    const first = start.value
    return items.value.slice(first, end.value).map((data, i) => ({ data, index: first + i }))
  })
  const wrapperProps = computed(() => ({
    style: {
      height: items.value.length * rowHeight() + 'px',
      paddingTop: start.value * rowHeight() + 'px',
      boxSizing: 'border-box' as const,
      '--tree-row-height': rowHeight() + 'px',
    },
  }))
  return { viewport, syncScroll, list, wrapperProps, scrollTo }
}
