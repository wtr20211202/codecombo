import { expect, test, type Page } from '@playwright/test'
import { fixedLocale, gotoAndUnlock, projectCardByName } from '../../tests/helpers'

async function expectFits(page: Page, selector: string) {
  const target = page.locator(selector).first()
  await expect(target).toBeVisible()
  await expect.poll(() => target.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
}

test('项目卡不等待 Git 徽标，手机上可搜索、清空、打开项目菜单', async ({ page }) => {
  await fixedLocale(page)
  await page.setViewportSize({ width: 390, height: 844 })
  let resume!: () => void
  const pending = new Promise<void>(resolve => { resume = resolve })
  const requested = page.waitForRequest('**/api/ahead-behind')
  await page.route('**/api/ahead-behind', async route => {
    await pending
    await route.continue()
  })
  try {
    await gotoAndUnlock(page, '/')
    await requested
    await expect(projectCardByName(page, 'simple-coding')).toBeVisible()
  } finally {
    resume()
  }

  const search = page.getByPlaceholder('搜索项目…')
  for (const width of [320, 390, 768, 1440]) {
    await page.setViewportSize({ width, height: 800 })
    for (const selector of ['.home-content', '.home-toolbar', '.home-grid']) await expectFits(page, selector)
    expect((await search.boundingBox())?.width).toBeGreaterThan(120)
  }

  await page.setViewportSize({ width: 390, height: 844 })
  await search.fill('no-such-project-e2e')
  await expect(page.getByText('没有匹配的项目')).toBeVisible()
  await page.getByRole('button', { name: '清空搜索' }).click()
  await expect(search).toBeFocused()
  await expect(search).toHaveValue('')
  await search.fill('no-such-project-e2e')
  await search.press('Escape')
  await expect(search).toHaveValue('')
  const card = projectCardByName(page, 'simple-coding')
  await card.locator('.project-menu-btn').press('Enter')
  await expect(page.getByText('重新定位', { exact: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByText('重新定位', { exact: true })).toBeHidden()
  await expect(page).toHaveURL(/\/$/)
})

test('唯一命中回车进入，侧栏展开时顶栏与欢迎页在编辑区内换行', async ({ page }) => {
  await fixedLocale(page)
  await page.setViewportSize({ width: 768, height: 680 })
  // git-test 等夹具可能位于主仓内，路径搜索会同时命中。隔离清单与上轮遗留的打开文件。
  await page.route('**/api/projects', async route => {
    const response = await route.fetch()
    const body = await response.json()
    body.data = body.data.filter((p: { name: string }) => p.name === 'simple-coding')
    await route.fulfill({ response, json: body })
  })
  await page.route('**/api/ui-state', route => route.fulfill({ json: { data: {} } }))
  await gotoAndUnlock(page, '/')
  const card = projectCardByName(page, 'simple-coding')
  await expect(card).toBeVisible()
  const search = page.getByPlaceholder('搜索项目…')
  const projectPath = await card.locator('.project-path').innerText()
  await search.fill(projectPath)
  await expect(page.locator('.toolbar-search kbd')).toBeVisible()
  await search.press('Enter')
  await expect(page).toHaveURL(/\/project$/)
  await expect(page.locator('.header-project-select')).toContainText('simple-coding')
  await expect(page.locator('.ide-side-resizer')).toBeVisible()
  await expectFits(page, '.ide-header')
  await expectFits(page, '.status-bar')
  await expect(page.getByTestId('statusbar-version')).toBeInViewport()
  await expectFits(page, '.welcome-root')
  await expectFits(page, '.welcome-grid')
  await expect(page.getByTestId('topbar-more')).toBeInViewport()
  await expect(page.locator('.welcome-root .action-item').first()).toBeInViewport()
})

test('清单加载失败时可重试，不误导为首次添加项目', async ({ page }) => {
  await fixedLocale(page)
  await page.route('**/api/projects', route => route.fulfill({ status: 503, json: {} }))
  await gotoAndUnlock(page, '/')
  await expect(page.locator('.home-empty')).toContainText('无法加载项目列表')
  await expect(page.getByText('添加第一个项目')).toHaveCount(0)
  await page.unroute('**/api/projects')
  await page.locator('.home-empty').getByRole('button', { name: '重试' }).click()
  await expect(projectCardByName(page, 'simple-coding')).toBeVisible()
})
