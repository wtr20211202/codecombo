import { test, expect, type APIRequestContext, type Page } from '@playwright/test'
import { DEFAULT_PASSWORD, fixedLocale, gotoAndUnlock, projectCardByName } from '../../tests/helpers'
import { API_BASE } from '../../tests/api-base'

/**
 * Ctrl+` 三态终端键（P-20261127-4，对标 VS Code/JetBrains 终端键位惯例）：
 *   ① 终端未开（或底栏在非 terminal tab）按 Ctrl+` → 面板开 + 焦点进活动 pane
 *      xterm helper textarea（开面板即聚焦，免二次鼠标）
 *   ② 面板已开、焦点在编辑器按 Ctrl+` → 面板不关 + 焦点进终端（旧纯开合行为
 *      在此场景把面板关掉，与「去终端」意图相反）
 *   ③ 面板已开、焦点已在终端按 Ctrl+` → 面板收起（保留 toggle 收尾语义）
 *   ④ 遮挡层（n-modal 备忘单）在场按 Ctrl+` → 不动作，焦点不被拽进遮挡层后面
 *      的面板（hasBlockingOverlay veto，评审 A3）
 *   ⑤ 分屏双 pane：Ctrl+` 聚焦落在 activePaneId 对应 pane（非盲取 tab.id）
 *   ⑥ Ctrl+Shift+` 新建即聚焦（含 TerminalView 随 v-if 挂载路径，useTerminalTabs
 *      createTerminal 对标 selectTab 的 nextTick+focus 先例）
 *
 * 前置态自管（esc-layered-dismiss 同款）：uiState 面板开合/tab 是服务端跨用例
 * 全局状态，beforeAll/afterAll 归零防布局残留污染后续 spec；终端会话 afterEach
 * 清理防残留进程。
 */

function unlockHeaders(): Promise<Record<string, string>> {
  return fetch(`${API_BASE}/api/lock/unlock`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password: DEFAULT_PASSWORD }),
  }).then(async (res) => {
    const token = ((await res.json()) as { token?: string }).token || ''
    return { 'Content-Type': 'application/json', 'X-Lock-Token': token }
  })
}

async function resetUiState(): Promise<void> {
  const headers = await unlockHeaders()
  await fetch(`${API_BASE}/api/ui-state`, {
    method: 'PUT',
    headers,
    body: JSON.stringify({ local: null }),
  })
}

async function getSimpleCodingProjectId(request: APIRequestContext): Promise<string> {
  const headers = await unlockHeaders()
  const res = await request.get(`${API_BASE}/api/projects`, { headers })
  const list = ((await res.json()) as { data?: { id: string; name: string }[] }).data || []
  const p = list.find(x => x.name === 'simple-coding')
  if (!p) throw new Error('simple-coding project not found')
  return p.id
}

/** 清空 simple-coding 项目的终端会话（服务端全局共享，防残留 tab/进程干扰） */
async function cleanupProjectTerminals(request: APIRequestContext, projectId: string) {
  const headers = await unlockHeaders()
  const res = await request.get(`${API_BASE}/api/terminals`, { headers })
  const list = ((await res.json()) as { data?: { id: string; projectId?: string }[] }).data || []
  for (const s of list) {
    if (s.projectId === projectId) {
      await request.delete(`${API_BASE}/api/terminals/${s.id}`, { headers })
    }
  }
}

async function openProjectPage(page: Page) {
  await fixedLocale(page)
  await gotoAndUnlock(page, `${API_BASE}/`)
  await projectCardByName(page, 'simple-coding').first().click()
  await page.waitForURL('**/project')
  // 解锁后延迟出现的默认密码提醒遮罩会拦截后续按键，先收起
  const pwdTip = page.locator('.n-modal').filter({ hasText: '建议修改默认密码' })
  try {
    await pwdTip.waitFor({ state: 'visible', timeout: 4000 })
    await pwdTip.getByRole('button', { name: '稍后提醒' }).click()
  } catch { /* 未出现则继续 */ }
}

/** 引导恢复落定拍：uiState 面板开合异步晚到会翻转归零后的首个按键语义（P-69 同款） */
async function settleRestore(page: Page) {
  await page.waitForTimeout(600)
}

/** 焦点归位 body：`?` 备忘单只在焦点不在输入面时呼出（终端聚焦让位 PTY） */
async function blurActive(page: Page) {
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur?.())
}

/** 焦点是否落在 xterm helper textarea（终端聚焦的事实形态，terminal-paste-file 同款断言） */
function isXtermFocused(page: Page): Promise<boolean> {
  return page.evaluate(() => (document.activeElement as HTMLElement | null)?.classList.contains('xterm-helper-textarea') ?? false)
}

/** 焦点是否落在底栏面板 DOM 子树内（三态「已聚焦」轴，useLayoutShell.contains 同口径） */
function isFocusInBottomPanel(page: Page): Promise<boolean> {
  return page.evaluate(() => {
    const panel = document.querySelector('[data-testid="bottom-panel"]')
    const el = document.activeElement as HTMLElement | null
    return !!panel && !!el && panel.contains(el)
  })
}

/** 活跃 tab 的 pane 清单（terminal-split 同款：锚定可见 tab，防他会话 strict violation） */
function activePanes(page: Page) {
  return page.locator('.term-tab-content:visible .term-pane')
}

/** 焦点落在第几个 pane（-1 = 不在任何 pane 内） */
function focusedPaneIndex(page: Page): Promise<number> {
  return page.evaluate(() => {
    const el = document.activeElement as HTMLElement | null
    const panes = Array.from(document.querySelectorAll('.term-tab-content .term-pane'))
      .filter((p) => {
        const root = p.closest('.term-tab-content')
        return !!root && (root as HTMLElement).offsetParent !== null
      })
    return panes.findIndex((p) => p.contains(el))
  })
}

/** 底栏归位到终端 tab 可见 + 恰一枚终端 tab（rail 钮幂等归一，terminal-split 同款） */
async function ensureSingleTerminalTab(page: Page) {
  for (let i = 0; i < 4; i++) {
    if (await page.locator('.term-toolbar').isVisible().catch(() => false)) break
    await page.locator('[data-testid="rail-terminal"]').click()
    await page.waitForTimeout(400)
  }
  await expect(page.locator('.term-toolbar')).toBeVisible({ timeout: 8000 })
  if ((await page.locator('.term-tab').count()) === 0) {
    await page.locator('.term-toolbar button[title="新建终端"]').click()
    await expect(page.locator('.term-tab')).toHaveCount(1, { timeout: 8000 })
  }
  await expect(page.locator('.term-tab-content:visible .xterm').last()).toBeVisible({ timeout: 10000 })
}

/** 打开 README.md 并点击编辑器正文（焦点离开底栏面板的确定性手段） */
async function focusEditor(page: Page) {
  await page.locator('.tree-list').getByText('README.md', { exact: true }).click()
  const editor = page.locator('.monaco-editor').first()
  await expect(editor).toBeVisible({ timeout: 10000 })
  await editor.locator('.view-lines').click()
  await expect.poll(() => page.evaluate(() => {
    const el = document.activeElement as HTMLElement | null
    return !!el && !!el.closest('.monaco-editor')
  })).toBe(true)
}

test.describe('Ctrl+` 三态终端键（P-20261127-4）', () => {
  let projectId = ''

  test.beforeAll(async () => {
    await resetUiState()
  })
  test.afterAll(async () => {
    await resetUiState()
  })
  test.beforeEach(async ({ page, request }) => {
    projectId = await getSimpleCodingProjectId(request)
    await cleanupProjectTerminals(request, projectId)
    await openProjectPage(page)
    await settleRestore(page)
  })
  test.afterEach(async ({ request }) => {
    try {
      await cleanupProjectTerminals(request, projectId)
    } catch { /* 清理失败不影响用例结论 */ }
  })

  test('三态闭环：未开→开+聚焦 / 编辑器焦点→聚焦不关 / 已聚焦→收回', async ({ page }) => {
    const bottomPanel = page.locator('[data-testid="bottom-panel"]')
    await ensureSingleTerminalTab(page)

    // 归一为「面板关」：UI 关闭钮（bottomTab 不变，TerminalView 仍挂载）
    await page.locator('.bottom-header button[title="关闭"]').click()
    await expect(bottomPanel).toBeHidden({ timeout: 3000 })

    // ① 未开按 Ctrl+`：面板开 + 焦点进活动 pane xterm（免二次鼠标）
    await page.keyboard.press('Control+`')
    await expect(bottomPanel).toBeVisible({ timeout: 3000 })
    await expect.poll(() => isXtermFocused(page)).toBe(true)

    // ② 焦点在编辑器按 Ctrl+`：面板不关 + 焦点进终端（旧行为在此关面板，与
    //    「去终端」意图相反——本断言是本次增强的核心回归面）
    await focusEditor(page)
    await page.keyboard.press('Control+`')
    await expect(bottomPanel).toBeVisible({ timeout: 3000 })
    await expect.poll(() => isXtermFocused(page)).toBe(true)
    await expect(page.locator('.term-toolbar')).toBeVisible()

    // ③ 焦点已在终端按 Ctrl+`：收回面板（保留现 toggle 收尾语义）
    await page.keyboard.press('Control+`')
    await expect(bottomPanel).toBeHidden({ timeout: 3000 })
  })

  test('遮挡层在场：Ctrl+` 不动作，焦点不被拽进遮挡层后面的面板', async ({ page }) => {
    const bottomPanel = page.locator('[data-testid="bottom-panel"]')
    await ensureSingleTerminalTab(page)

    // 快捷键备忘单（n-modal）在场：? 键呼出（先焦点归位，终端聚焦时 ? 让位 PTY）
    await blurActive(page)
    await page.keyboard.press('?')
    const help = page.locator('.n-modal')
    await expect(help).toBeVisible({ timeout: 5000 })

    // 遮挡态按 Ctrl+`：键位整体让位——面板开合不动、焦点留在遮挡层内
    await page.keyboard.press('Control+`')
    await expect(help).toBeVisible({ timeout: 3000 })
    await expect(bottomPanel).toBeVisible()
    await expect.poll(() => page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null
      return !!el && !!el.closest('.n-modal')
    })).toBe(true)
    await expect.poll(() => isXtermFocused(page)).toBe(false)

    // 遮挡收场后链恢复工作：Esc 关备忘单（naive 自理），Ctrl+` 三态照常
    await page.keyboard.press('Escape')
    await expect(help).toBeHidden({ timeout: 5000 })
    await page.keyboard.press('Control+`')
    await expect.poll(() => isXtermFocused(page)).toBe(true)
  })

  test('分屏双 pane：Ctrl+` 聚焦落在 activePaneId 对应 pane（非盲取 tab.id）', async ({ page }) => {
    await ensureSingleTerminalTab(page)
    await blurActive(page)

    // 水平拆分 → 双 pane；splitTab 后 activePaneId = 新建 secondary（useTerminalTabs 既有语义）
    await page.locator('.term-toolbar .term-tool-btn[title="水平拆分"]').click()
    await page.locator('.n-dropdown:visible').getByText('水平拆分', { exact: true }).click()
    await expect(activePanes(page)).toHaveCount(2, { timeout: 8000 })

    // 拆分后未点过任何 pane（activePaneId=secondary）+ 焦点在编辑器：
    // Ctrl+` 应聚焦第 2 pane（盲取 tab.id 会误落第 1 pane）
    await focusEditor(page)
    await page.keyboard.press('Control+`')
    await expect.poll(() => focusedPaneIndex(page), { timeout: 5000 }).toBe(1)

    // 点主 pane（handlePaneClick → activePaneId=tab.id）→ 焦点回编辑器 → Ctrl+` 落主 pane
    await activePanes(page).nth(0).click()
    await focusEditor(page)
    await page.keyboard.press('Control+`')
    await expect.poll(() => focusedPaneIndex(page), { timeout: 5000 }).toBe(0)

    // 点副 pane（activePaneId=panes[1]）→ 焦点回编辑器 → Ctrl+` 落副 pane
    await activePanes(page).nth(1).click()
    await focusEditor(page)
    await page.keyboard.press('Control+`')
    await expect.poll(() => focusedPaneIndex(page), { timeout: 5000 }).toBe(1)
  })

  test('Ctrl+Shift+` 新建即聚焦：TerminalView 随 v-if 挂载路径（非 terminal tab 起步）', async ({ page }) => {
    const bottomPanel = page.locator('[data-testid="bottom-panel"]')
    await ensureSingleTerminalTab(page)

    // 收在非 terminal tab（TerminalView 随 v-if 卸载）+ 关面板：覆盖 createNewTerminal
    // 双 nextTick 等 v-if 挂载后创建、新建 tab 挂载后聚焦的全时序
    await page.locator('.bottom-tabs button').filter({ hasText: 'Git' }).click()
    await page.locator('.bottom-header button[title="关闭"]').click()
    await expect(bottomPanel).toBeHidden({ timeout: 3000 })

    await page.keyboard.press('Control+Shift+`')
    await expect(bottomPanel).toBeVisible({ timeout: 8000 })
    await expect(page.locator('.term-tab')).toHaveCount(1, { timeout: 8000 })
    await expect.poll(() => isXtermFocused(page)).toBe(true)
  })
})
