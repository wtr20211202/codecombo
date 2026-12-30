import { test, expect, type Page, type Locator } from '@playwright/test'
import { fixedLocale, gotoAndUnlock, projectCardByName } from '../../tests/helpers'

// 提交历史作者多选筛选（P-20261208-1）：作者输入升级 n-select 多选 tag（候选池
// = 已加载行 distinct 作者增量累积），服务端多 --author OR 并集。
// 两场景：① 选两作者并集；② 搜索与作者多选组合（搜索词不得被冲掉）。

async function enterProject(page: Page) {
  await gotoAndUnlock(page, '/')
  const projectCard = projectCardByName(page, 'simple-coding').first()
  await projectCard.click()
  await page.waitForURL('**/project')
}

/** 点击 rail 直到面板进入期望可见态（toggle 语义，最多 3 次；regression-probe 同款） */
async function railToggleUntil(page: Page, title: string, target: () => Promise<boolean>) {
  for (let i = 0; i < 3; i++) {
    if (await target()) return
    await page.locator(`.rail-btn[title="${title}"]`).click()
    for (let w = 0; w < 6; w++) {
      if (await target()) return
      await page.waitForTimeout(500)
    }
  }
  expect(await target()).toBe(true)
}

/** 打开底部 Git 面板并确保提交工具栏稳定可见（迟到的 uiState 恢复会翻走底部
 *  tab——翻转时重新点开并复验；regression-probe 同款） */
async function openBottomGitStable(page: Page) {
  const toolbar = page.locator('.commits-toolbar')
  for (let i = 0; i < 3; i++) {
    await railToggleUntil(page, 'Git 管理', async () =>
      (await toolbar.isVisible().catch(() => false)))
    let stable = true
    for (let w = 0; w < 4; w++) {
      await page.waitForTimeout(500)
      if (!(await toolbar.isVisible().catch(() => false))) { stable = false; break }
    }
    if (stable) {
      try { await page.locator('.commit-item .commit-meta:visible').first().waitFor({ state: 'visible', timeout: 6000 }) } catch { stable = false }
    }
    if (stable) return
  }
  await expect(toolbar).toBeVisible({ timeout: 5000 })
}

const visibleRowAuthors = (page: Page) =>
  page.locator('.commit-item .commit-meta-author:visible').allTextContents()

/** 打开作者多选下拉，返回可见候选作者名（候选池=已加载行 distinct 作者） */
async function openAuthorDropdown(page: Page, toolbar: Locator) {
  const select = toolbar.locator('[data-testid="commits-author-filter"]')
  await select.click()
  const option = page.locator('.n-base-select-option')
  await option.first().waitFor({ state: 'visible', timeout: 5000 })
  return { select, option }
}

test('作者多选：选两作者并集，列表只含选中作者', async ({ page }) => {
  await fixedLocale(page)
  await enterProject(page)
  await openBottomGitStable(page)
  const toolbar = page.locator('.commits-toolbar')
  const itemCount = () => page.locator('.commit-item').count()
  await expect.poll(itemCount, { timeout: 10000 }).toBeGreaterThan(0)

  const { option } = await openAuthorDropdown(page, toolbar)
  const names = await option.allTextContents()
  const clean = names.map(n => n.trim()).filter(n => n.length > 0)
  expect(clean.length, '候选池应含已加载行的 distinct 作者').toBeGreaterThan(0)

  // 选中候选池前两位（不足两位时全选 + 自由 tag 兜底补一位不存在的作者——
  // OR 并集语义下不影响「行作者必属选中集」断言）
  const pick = clean.slice(0, 2)
  for (const name of pick) {
    await page.locator('.n-base-select-option').filter({ hasText: name }).first().click()
  }
  if (pick.length < 2) {
    await page.keyboard.insertText('no-such-author-xyz')
    await page.keyboard.press('Enter')
    pick.push('no-such-author-xyz')
  }
  await page.keyboard.press('Escape')

  // 并集：所有可见行作者 ∈ 选中集，且列表非空
  await expect.poll(itemCount, { timeout: 5000 }).toBeGreaterThan(0)
  const authors = await visibleRowAuthors(page)
  expect(authors.length).toBeGreaterThan(0)
  for (const a of authors) {
    expect(pick.some(p => a.includes(p)), `行作者「${a}」应在选中集 ${JSON.stringify(pick)} 内`).toBeTruthy()
  }

  // 去掉一位（Backspace 删末位 tag）→ 收窄为单作者（两作者都存在时）
  if (clean.length >= 2) {
    const select = toolbar.locator('[data-testid="commits-author-filter"]')
    await select.click()
    await page.keyboard.press('Backspace')
    await page.keyboard.press('Escape')
    await expect.poll(async () => (await visibleRowAuthors(page)).length, { timeout: 5000 }).toBeGreaterThan(0)
    const rest = await visibleRowAuthors(page)
    const remaining = pick[0]!
    for (const a of rest) {
      expect(a.includes(remaining), `删一位后行作者「${a}」应只剩 ${remaining}`).toBeTruthy()
    }
  }
})

test('作者多选与搜索组合：改选作者不冲掉搜索词', async ({ page }) => {
  await fixedLocale(page)
  await enterProject(page)
  await openBottomGitStable(page)
  const toolbar = page.locator('.commits-toolbar')
  const itemCount = () => page.locator('.commit-item').count()

  // 先进搜索态
  const search = toolbar.getByPlaceholder('搜索提交…')
  await search.fill('feat')
  await search.press('Enter')
  await expect.poll(itemCount, { timeout: 10000 }).toBeGreaterThan(0)

  // 搜索态下点选一位候选池作者 → 本地二次过滤（OR 单人=该作者），搜索词保留
  const { option } = await openAuthorDropdown(page, toolbar)
  const firstName = (await option.first().textContent())?.trim() || ''
  expect(firstName.length).toBeGreaterThan(0)
  await page.locator('.n-base-select-option').filter({ hasText: firstName }).first().click()
  await page.keyboard.press('Escape')

  await expect.poll(itemCount, { timeout: 5000 }).toBeGreaterThan(0)
  const authors = await visibleRowAuthors(page)
  for (const a of authors) {
    expect(a.includes(firstName), `搜索+作者过滤后行作者「${a}」应全部为 ${firstName}`).toBeTruthy()
  }
  // 搜索词未被冲掉（评审③：作者筛选变更统一走 searchCommits 本地二次过滤）
  await expect(search).toHaveValue('feat')
})
