import { test, expect, type Page } from '@playwright/test'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { execFileSync } from 'node:child_process'
import { DEFAULT_PASSWORD, fixedLocale, gotoAndUnlock } from '../../tests/helpers'
import { API_BASE } from '../../tests/api-base'
import { serverPath } from '../../tests/dualpath'

/**
 * 文件浏览器侧栏宽度把手 E2E（P-20261204-2）——.ide-side-resizer 独立历史实现
 * （SidePanel.vue，Pointer Events + capture/cancel/blur）专面；SidebarResizer 族
 * 由 remote-sidebar-resize.spec.ts 覆盖。
 *   ① 拖宽/拖窄回归：pointer 拖拽 → #side-panel 实时变宽，松开生效
 *   ② 钳制边界反馈（S2①）：请求宽越 500/180 时把手挂 at-clamp-edge（cursor
 *     not-allowed），消除「零位移零反馈」的拖不动错觉；回入区间摘除
 *   ③ 触屏模拟（S1）：pointerType touch 事件链照常调宽 + touch-action:none
 *   ④ pointercancel / window blur 兜底 teardown（S1）：拖拽态/光标类/全局
 *     userSelect 不残留——「松开还在拖动」粘滞根修
 *   ⑤ 几何契约（S2③）：命中区内收贴面板侧（margin-left -8px、右缘齐分界线），
 *     主区侧零重叠
 *   ⑥ 布局锁定对照（S2②）：锁定拖拽短路原地不动 + 轻提示 toast（防修了
 *     capture 而用户实际命中的是锁定）
 * 自备临时仓库（README + docs/），afterAll 清理 + uiState 清空不给邻域留残留。
 */

const REPO_DIR = path.join(os.tmpdir(), 'sc-e2e-side-resize')
const PROJ = 'e2e-side-resize'
/** #side-panel 内联宽度样式断言（出厂 280 / 钳制 180 / 上界 500） */
const widthStyle = (w: number) => new RegExp(`width:\\s*${w}px`)

function git(cwd: string, args: string[]) {
  return execFileSync('git', ['-c', 'user.name=e2e', '-c', 'user.email=e2e@test.local', ...args], { cwd, encoding: 'utf8' }).trim()
}

async function unlockHeaders(): Promise<Record<string, string>> {
  const res = await fetch(`${API_BASE}/api/lock/unlock`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password: DEFAULT_PASSWORD }),
  })
  const token = ((await res.json()) as { token?: string }).token || ''
  return { 'Content-Type': 'application/json', 'X-Lock-Token': token }
}

async function registerProject(headers: Record<string, string>, name: string, dir: string): Promise<string> {
  const res = await fetch(`${API_BASE}/api/projects`, {
    method: 'POST', headers, body: JSON.stringify({ name, path: serverPath(dir) }),
  })
  expect([200, 201]).toContain(res.status)
  const body = (await res.json()) as { data?: { id?: string } }
  return body.data?.id || ''
}

let projectId = ''

test.beforeAll(async () => {
  const headers = await unlockHeaders()
  const stale = await (await fetch(`${API_BASE}/api/projects`, { headers })).json()
  for (const p of ((stale?.data || []) as { id: string; name: string }[])) {
    if (p.name === PROJ) {
      await fetch(`${API_BASE}/api/projects/${p.id}`, { method: 'DELETE', headers })
    }
  }
  try { fs.rmSync(REPO_DIR, { recursive: true, force: true }) } catch { /* 残留忽略 */ }
  fs.mkdirSync(path.join(REPO_DIR, 'docs'), { recursive: true })
  execFileSync('git', ['init'], { cwd: REPO_DIR })
  execFileSync('git', ['config', 'core.autocrlf', 'false'], { cwd: REPO_DIR })
  execFileSync('git', ['config', 'user.name', 'e2e'], { cwd: REPO_DIR })
  execFileSync('git', ['config', 'user.email', 'e2e@test.local'], { cwd: REPO_DIR })
  fs.writeFileSync(path.join(REPO_DIR, 'README.md'), 'side resize baseline\n')
  fs.writeFileSync(path.join(REPO_DIR, 'docs', 'note.md'), 'doc\n')
  git(REPO_DIR, ['add', '.'])
  git(REPO_DIR, ['commit', '-m', 'root: 侧栏把手基线'])
  projectId = await registerProject(headers, PROJ, REPO_DIR)
})

test.afterAll(async () => {
  const headers = await unlockHeaders()
  const token = headers['X-Lock-Token']
  const list = await (await fetch(`${API_BASE}/api/projects`, { headers })).json()
  for (const p of ((list?.data || []) as { id: string; name: string }[])) {
    if (p.name === PROJ) {
      await fetch(`${API_BASE}/api/projects/${p.id}`, { method: 'DELETE', headers: { 'X-Lock-Token': token } })
    }
  }
  try { fs.rmSync(REPO_DIR, { recursive: true, force: true }) } catch { /* 占用忽略 */ }
  // 清 uiState（layout/sidePanelWidth 等随实例记录整体清掉，不给邻域 spec 留残留）
  await fetch(`${API_BASE}/api/ui-state`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json', 'X-Lock-Token': token },
    body: JSON.stringify({ local: null }),
  })
})

/** 进入项目页并保证文件树可见。每用例先清 uiState 再 reload：前序用例/重试
 *  残留（宽度记忆/锁定态等）不再作为依赖，行为只由本用例驱动 */
async function enterProject(page: Page) {
  await fixedLocale(page)
  await gotoAndUnlock(page, `${API_BASE}/`)
  await page.evaluate(async () => {
    // 页内同源 fetch 自动携带 HttpOnly 锁 cookie（P-20261019-2 起无头可带）
    await fetch('/api/ui-state', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ local: null }),
    })
  })
  await page.reload()
  await gotoAndUnlock(page, `${API_BASE}/`)
  await page.locator('.project-card').filter({ hasText: PROJ }).first().click()
  await page.waitForURL('**/project')
  for (let i = 0; i < 3; i++) {
    if (await page.locator('.file-tree .item-name').first().isVisible().catch(() => false)) break
    await page.locator('[data-testid="rail-files"]').click()
    await page.waitForTimeout(600)
  }
}

function sidePanel(page: Page) {
  return page.locator('#side-panel')
}

function resizer(page: Page) {
  return page.locator('.ide-side-resizer')
}

/** 抓住把手水平拖 dx px（真实 mouse 输入：down → move(steps) → up） */
async function dragResizer(page: Page, dx: number) {
  const box = await resizer(page).boundingBox()
  expect(box, '宽度把手应有 boundingBox').toBeTruthy()
  const cx = box!.x + box!.width / 2
  const cy = box!.y + 200
  await page.mouse.move(cx, cy)
  await page.mouse.down()
  await page.mouse.move(cx + dx, cy, { steps: 5 })
}

test.describe('文件浏览器侧栏把手（.ide-side-resizer）', () => {
  test('拖宽/拖窄实时生效；越界钳制并在边界拖动时挂 at-clamp-edge 光标反馈', async ({ page }) => {
    await enterProject(page)
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(280))

    // 右拖 +120：实时变宽（pointer capture 后事件沿祖先链达 document 监听）
    await dragResizer(page, 120)
    await page.mouse.up()
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(400), { timeout: 3000 })

    // 左拖远超下界（400-300=100 < 180）：收在 180 钳制
    await dragResizer(page, -300)
    await page.mouse.up()
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(180), { timeout: 3000 })

    // 边界反馈（S2①）：已在 180 再向左拖（raw 620-640 < 180）——拖动中把手挂
    // at-clamp-edge，cursor 切 not-allowed（光标反馈，消除零位移零反馈错觉）
    const box = await resizer(page).boundingBox()
    const cx = box!.x + box!.width / 2
    const cy = box!.y + 200
    await page.mouse.move(cx, cy)
    await page.mouse.down()
    await page.mouse.move(cx - 200, cy, { steps: 5 })
    await expect(resizer(page)).toHaveClass(/at-clamp-edge/)
    await expect(resizer(page)).toHaveCSS('cursor', 'not-allowed')
    // 回入区间：反馈即时摘除（可拖感恢复）
    await page.mouse.move(cx + 100, cy, { steps: 3 })
    await expect(resizer(page)).not.toHaveClass(/at-clamp-edge/)
    await page.mouse.up()
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(280), { timeout: 3000 })

    // 上界 500：从 280 右拖 +400（raw 680 > 500）——拖动中同样挂反馈、松开收 500
    await dragResizer(page, 400)
    await expect(resizer(page)).toHaveClass(/at-clamp-edge/)
    await expect(resizer(page)).toHaveCSS('cursor', 'not-allowed')
    await page.mouse.up()
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(500), { timeout: 3000 })
    // 松开后把手 cursor 回 col-resize、反馈类摘除（拖拽态不残留）
    await expect(resizer(page)).not.toHaveClass(/at-clamp-edge/)
    await expect(resizer(page)).toHaveCSS('cursor', 'col-resize')
  })

  test('pointercancel / window blur 兜底 teardown：拖拽态与 userSelect 不残留', async ({ page }) => {
    await enterProject(page)
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(280))

    // 触屏手势接管路径（pointercancel）：拖到一半派发 cancel——teardown 统一收口
    // （280 起：拖 +100 → 实时 380；cancel 后停在 380）
    await dragResizer(page, 100)
    await expect(resizer(page)).toHaveClass(/is-resizing/)
    expect(await page.evaluate(() => document.querySelector('.ide-root')!.classList.contains('resizing'))).toBe(true)
    expect(await page.evaluate(() => document.body.style.userSelect)).toBe('none')
    await resizer(page).dispatchEvent('pointercancel', { bubbles: true, cancelable: true })
    await expect(resizer(page)).not.toHaveClass(/is-resizing/)
    expect(await page.evaluate(() => document.querySelector('.ide-root')!.classList.contains('resizing'))).toBe(false)
    expect(await page.evaluate(() => document.body.style.userSelect)).toBe('')
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(380))
    // cancel 后继续 pointermove：宽度不再跟随（监听已摘，粘滞根修断言）
    await resizer(page).dispatchEvent('pointermove', { bubbles: true, clientX: 1200 })
    await page.waitForTimeout(200)
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(380))
    await page.mouse.up() // 收回物理按键：teardown 后 up 落空无害

    // Alt-Tab 路径（window blur）：拖到一半失焦——同样不留残留（380 起 +100 → 480）
    await dragResizer(page, 100)
    await expect(resizer(page)).toHaveClass(/is-resizing/)
    await page.evaluate(() => window.dispatchEvent(new Event('blur')))
    await expect(resizer(page)).not.toHaveClass(/is-resizing/)
    expect(await page.evaluate(() => document.body.style.userSelect)).toBe('')
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(480))
    // 兜底后拖拽链路可用（可恢复性）：480 起 +60 → raw 540 收在上界钳制 500
    await dragResizer(page, 60)
    await page.mouse.up()
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(500), { timeout: 3000 })
    await expect(resizer(page)).not.toHaveClass(/is-resizing/)
  })

  test('触屏模拟（pointerType touch）：touch-action:none + touch 事件链照常调宽', async ({ page }) => {
    await enterProject(page)
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(280))

    // touch-action:none（触屏手势接管的独立根因）：把手计算样式恒 none
    expect(await resizer(page).evaluate((el) => getComputedStyle(el).touchAction)).toBe('none')

    // touch 指针事件链（合成派发——pointerId 非激活态时 setPointerCapture 抛
    // NotFoundError，被 try/catch 吸收、document 级监听兜底，链路照常成立）
    const box = await resizer(page).boundingBox()
    const cx = box!.x + box!.width / 2
    const cy = box!.y + 200
    await resizer(page).dispatchEvent('pointerdown', {
      bubbles: true, cancelable: true, pointerId: 7, pointerType: 'touch', isPrimary: true, button: 0, buttons: 1, clientX: cx, clientY: cy,
    })
    await expect(resizer(page)).toHaveClass(/is-resizing/)
    await resizer(page).dispatchEvent('pointermove', { bubbles: true, pointerId: 7, pointerType: 'touch', isPrimary: true, buttons: 1, clientX: cx + 90, clientY: cy })
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(370), { timeout: 3000 })
    await resizer(page).dispatchEvent('pointerup', { bubbles: true, pointerId: 7, pointerType: 'touch', isPrimary: true, button: 0, clientX: cx + 90, clientY: cy })
    await expect(resizer(page)).not.toHaveClass(/is-resizing/)
  })

  test('命中区几何：内收贴面板侧（左溢 8px），右缘齐分界线、主区侧零重叠', async ({ page }) => {
    await enterProject(page)
    const panelBox = await sidePanel(page).boundingBox()
    const box = await resizer(page).boundingBox()
    expect(panelBox && box, '侧栏/把手均应有 boundingBox').toBeTruthy()

    // CSS 契约：命中区内收贴面板侧（左溢 8px、右溢 0）
    const margins = await resizer(page).evaluate((el) => {
      const cs = getComputedStyle(el)
      return { left: cs.marginLeft, right: cs.marginRight, width: cs.width }
    })
    expect(margins.left).toBe('-8px')
    expect(margins.right).toBe('0px')
    expect(margins.width).toBe('8px')

    // 几何契约：把手右缘与侧栏分界线齐平（改前整带落在主区侧 [线, 线+8]、
    // 对准分界线抓取常落空），且不越入主区
    const handleRight = box!.x + box!.width
    const panelRight = panelBox!.x + panelBox!.width
    expect(Math.abs(handleRight - panelRight), '把手右缘应齐平分界线').toBeLessThanOrEqual(0.5)
    expect(box!.x, '把手整带应在面板侧').toBeGreaterThanOrEqual(panelBox!.x)
  })

  test('布局锁定对照（S2②）：拖拽短路原地不动 + 轻提示 toast 说明原因', async ({ page }) => {
    await enterProject(page)
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(280))

    await page.locator('[data-testid="topbar-layout-lock"]').click()
    await expect(page.locator('[data-testid="topbar-layout-lock"]')).toHaveClass(/active/)

    // 锁定拖拽：宽度原地不动 + toast 轻提示（静默短路可见化）
    await dragResizer(page, -120)
    await page.mouse.up()
    await page.waitForTimeout(300)
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(280))
    await expect(page.locator('.n-message').filter({ hasText: '布局已锁定' })).toBeVisible({ timeout: 5000 })

    // 解锁后拖拽恢复（同一会话内自愈，不残留 toast 门控死态）
    await page.locator('[data-testid="topbar-layout-lock"]').click()
    await expect(page.locator('[data-testid="topbar-layout-lock"]')).not.toHaveClass(/active/)
    await dragResizer(page, 80)
    await page.mouse.up()
    await expect(sidePanel(page)).toHaveAttribute('style', widthStyle(360), { timeout: 3000 })
  })
})
