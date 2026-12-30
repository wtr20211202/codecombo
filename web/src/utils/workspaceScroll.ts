/** 保留列表上下文，只滚动到足以看清目标行的位置。 */
export function revealRow(el: HTMLElement | null, top: number, height: number) {
  if (!el || !el.clientHeight || top < 0) return
  if (top < el.scrollTop) el.scrollTop = top
  else if (top + height > el.scrollTop + el.clientHeight) {
    el.scrollTop = Math.min(top, top + height - el.clientHeight)
  }
}

/** 文件树是等高虚拟列表，翻页保留一行作为参照。 */
export function navigateTree(e: KeyboardEvent, el: HTMLElement | null, height: number, index: number, count: number) {
  if (!count || e.isComposing || e.defaultPrevented) return
  const page = Math.max(1, Math.floor((el?.clientHeight ?? 0) / height) - 1)
  let next: number
  switch (e.key) {
    case 'ArrowDown': next = index + 1; break
    case 'ArrowUp': next = index - 1; break
    case 'PageUp': next = index - page; break
    case 'PageDown': next = index + page; break
    case 'Home': next = 0; break
    case 'End': next = count - 1; break
    default: return
  }
  e.preventDefault()
  next = Math.max(0, Math.min(count - 1, next))
  revealRow(el, next * height, height)
  return next
}

/** 标签上左右键只移动焦点，Enter / Space 确认。保留系统及工作台组合键。 */
export function focusSiblingTab(e: KeyboardEvent) {
  if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || e.isComposing || e.defaultPrevented) return
  const tab = e.currentTarget as HTMLElement
  let target: Element | null | undefined
  switch (e.key) {
    case 'Home': target = tab.parentElement?.firstElementChild; break
    case 'End': target = tab.parentElement?.lastElementChild; break
    case 'ArrowLeft': target = tab.previousElementSibling; break
    case 'ArrowRight': target = tab.nextElementSibling; break
    default: return
  }
  if (target instanceof HTMLElement && target.getAttribute('role') === 'tab') {
    e.preventDefault()
    target.focus()
  }
}

/** 普通鼠标滚轮驱动横向标签栏，触控板横滑、缩放与滚动边界交还浏览器。 */
export function onTabsWheel(e: WheelEvent) {
  if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.shiftKey || e.deltaX || !e.deltaY) return
  const el = e.currentTarget as HTMLElement | null
  if (!el) return
  const max = el.scrollWidth - el.clientWidth
  if (max <= 0 || (e.deltaY < 0 ? el.scrollLeft <= 0 : el.scrollLeft >= max - 0.5)) return
  e.preventDefault()
  const unit = e.deltaMode === 1 ? 20 : e.deltaMode === 2 ? el.clientWidth : 1
  el.scrollLeft += e.deltaY * unit
}
