import { expect, test } from '@playwright/test'
import { fixedLocale, gotoAndUnlock, projectCardByName } from '../../tests/helpers'

test('两万行目录跳至末尾再返回首页，渲染行数保持有界', async ({ page }) => {
  await fixedLocale(page)
  const data = Array.from({ length: 20000 }, (_, i) => {
    const name = 'item-' + String(i).padStart(5, '0') + '.txt'
    return { name, path: name, isDir: false, size: 1 }
  })
  await page.route('**/api/projects/*/file-tree*', route => route.fulfill({ json: { data } }))
  await gotoAndUnlock(page, '/')
  await projectCardByName(page, 'simple-coding').first().click()
  const tree = page.locator('.file-tree .tree-list').first()
  const rows = tree.locator('.tree-item')
  await expect(rows.first()).toContainText('item-00000')
  for (const [key, name] of [['End', 'item-19999'], ['Home', 'item-00000']] as const) {
    await tree.press(key)
    const selected = tree.locator('.tree-item.focused')
    await expect(selected).toContainText(name)
    await expect(selected).toBeInViewport()
    expect(await rows.count()).toBeLessThan(100)
  }
})
