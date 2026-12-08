import { test, expect, type Page, type Route } from '@playwright/test'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { execFileSync } from 'node:child_process'
import {
  clearNotesViewUiState, closeNotesOverlayIfOpen, DEFAULT_PASSWORD, fixedLocale, gotoAndUnlock, projectCardByName,
} from '../../tests/helpers'
import { API_BASE } from '../../tests/api-base'
import { serverPath } from '../../tests/dualpath'

/**
 * 笔记保存串行车道 + 409 静默 + 冲突条悬浮（P-20261205-1）E2E。
 *
 * 根因链（用户实测「输入时经常提示被其他修改」）：自动保存唯一的并发门是状态检查，
 * PUT 时延 > 防抖窗时第二发携过期基准 → 服务端严格时间戳比对 409 → 冲突条里的
 * 「服务端版本」正是本窗自己刚存的内容；首次假冲突后每次保存必 409（粘滞）。
 *   1. 慢 PUT（响应延迟 2500ms）下连续输入含停顿与失焦：零冲突条、零全局红 toast、
 *      同篇任一时刻至多一发 PUT 在途（车道串行的可观测面）、末态正文落盘一致
 *   2. 真冲突注入：冲突条悬浮出现且 textarea 几何不变（S5）、无全局红 toast、无拦截器
 *      console.error（S4）；三动作 data-testid 不变；裁决后迟到 409 不重挂
 *      （存量两例 toBeHidden 即时通过钉不住迟到重挂——这里等迟到响应送达后再观察 1.2s）
 *   3. 慢 PUT（5000ms）下 Ctrl+S 命名追问不迟到（等待封顶 1.5s），改名挂到在途链之后
 *      只补发一发
 * 自备临时仓库与项目，afterAll 清理（范式与 notes-global.spec 对称）。
 */

const REPO = path.join(os.tmpdir(), 'sc-e2e-notes-save-lane')
const PROJ = 'e2e-notes-save-lane'

let projId = ''
let headers: Record<string, string> = { 'Content-Type': 'application/json' }

function git(cwd: string, args: string[]) {
  return execFileSync('git', ['-c', 'user.name=e2e', '-c', 'user.email=e2e@test.local', ...args], { cwd, encoding: 'utf8' }).trim()
}

async function unlockHeaders(): Promise<Record<string, string>> {
  const res = await fetch(`${API_BASE}/api/lock/unlock`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password: DEFAULT_PASSWORD }),
  })
  const token = ((await res.json()) as { token?: string }).token || ''
  return { 'Content-Type': 'application/json', 'X-Lock-Token': token }
}

function makeRepo(dir: string) {
  fs.mkdirSync(dir, { recursive: true })
  execFileSync('git', ['init'], { cwd: dir })
  execFileSync('git', ['config', 'core.autocrlf', 'false'], { cwd: dir })
  execFileSync('git', ['config', 'user.name', 'e2e'], { cwd: dir })
  execFileSync('git', ['config', 'user.email', 'e2e@test.local'], { cwd: dir })
  fs.writeFileSync(path.join(dir, 'README.md'), '# notes-save-lane e2e\n')
  git(dir, ['add', '.'])
  git(dir, ['commit', '-m', 'root: 笔记保存车道基线'])
}

interface NoteMeta { id: string; title: string }

async function globalList(trash = false): Promise<NoteMeta[]> {
  const res = await fetch(`${API_BASE}/api/notes${trash ? '?trash=1' : ''}`, { headers })
  expect(res.status).toBe(200)
  return ((await res.json()) as { data?: NoteMeta[] }).data ?? []
}

/** 清空笔记库（在册+回收站彻底删除）——用例的确定性起点 */
async function purgeAllGlobal(): Promise<void> {
  for (const view of [await globalList(), await globalList(true)]) {
    for (const n of view) {
      await fetch(`${API_BASE}/api/notes/${n.id}?purge=1`, { method: 'DELETE', headers })
    }
  }
}

async function apiCreate(title: string, content: string): Promise<string> {
  const res = await fetch(`${API_BASE}/api/notes`, {
    method: 'POST', headers, body: JSON.stringify({ title, content }),
  })
  expect(res.status).toBe(201)
  return ((await res.json()) as { data?: { id?: string } }).data?.id || ''
}

async function apiContent(id: string): Promise<string | undefined> {
  const res = await fetch(`${API_BASE}/api/notes/${id}`, { headers })
  if (res.status !== 200) return undefined
  return ((await res.json()) as { data?: { content?: string } }).data?.content
}

async function openNotesPanel(page: Page) {
  const panel = page.locator('[data-testid="notes-panel"]')
  if (!(await panel.isVisible().catch(() => false))) {
    await page.locator('[data-testid="rail-notes"]').click()
  }
  try {
    await panel.waitFor({ state: 'visible', timeout: 2500 })
  } catch {
    await page.locator('[data-testid="rail-notes"]').click()
    await panel.waitFor({ state: 'visible', timeout: 5000 })
  }
  return panel
}

/** 浮点几何近似相等（boundingBox 在非整数 DPR/字体度量下带小数） */
function nearly(a: number | undefined, b: number | undefined): boolean {
  return a !== undefined && b !== undefined && Math.abs(a - b) < 0.6
}

// ── PUT 延迟与观测 ──
// page.route 把 /api/notes/<id> 的 PUT 响应延迟 delayMs 后才交还浏览器：route.fetch
// 即时到达服务端——忠实于「服务端已落盘、响应在路上」的慢链路形态（远程隧道/代理/
// 高负载）。同时记录每发 PUT 的载荷/终态与同时在途峰值（车道串行的可观测面）
interface PutRecord {
  url: string
  body: { content: string; title?: string; baseUpdatedAt?: string }
  status?: number
}

async function delayNotePuts(page: Page, delayMs: number) {
  const puts: PutRecord[] = []
  const state = { inflight: 0, maxInflight: 0 }
  await page.route('**/api/notes/*', async (route: Route) => {
    if (route.request().method() !== 'PUT') return route.continue()
    const rec: PutRecord = { url: route.request().url(), body: route.request().postDataJSON() as PutRecord['body'] }
    puts.push(rec)
    state.inflight += 1
    state.maxInflight = Math.max(state.maxInflight, state.inflight)
    try {
      const resp = await route.fetch()
      await new Promise(resolve => setTimeout(resolve, delayMs))
      rec.status = resp.status()
      await route.fulfill({ response: resp })
    } finally {
      state.inflight -= 1
    }
  })
  return {
    puts,
    state,
    /** 全部在途 PUT 响应送达浏览器 */
    settle: () => expect.poll(() => state.inflight, { timeout: 20000 }).toBe(0),
  }
}

/** 收集页面 console.error 文本（S4：409 不再触发拦截器 console.error） */
function collectConsoleErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('console', (m) => { if (m.type() === 'error') errors.push(m.text()) })
  return errors
}

/** 全局红 toast（axios 响应拦截器）里出现冲突文案的条数 */
function conflictToasts(page: Page) {
  return page.locator('.n-message').filter({ hasText: '笔记已被外部修改' })
}

test.beforeAll(async () => {
  headers = await unlockHeaders()
  const stale = (await (await fetch(`${API_BASE}/api/projects`, { headers })).json()) as { data?: { id: string; name: string }[] }
  for (const p of stale.data ?? []) {
    if (p.name === PROJ) await fetch(`${API_BASE}/api/projects/${p.id}`, { method: 'DELETE', headers })
  }
  try { fs.rmSync(REPO, { recursive: true, force: true }) } catch { /* 残留忽略 */ }
  makeRepo(REPO)
  const res = await fetch(`${API_BASE}/api/projects`, {
    method: 'POST', headers, body: JSON.stringify({ name: PROJ, path: serverPath(REPO) }),
  })
  expect([200, 201]).toContain(res.status)
  projId = ((await res.json()) as { data?: { id?: string } }).data?.id || ''
  expect(projId).not.toBe('')
})

test.afterAll(async () => {
  headers = await unlockHeaders()
  await purgeAllGlobal()
  if (projId) await fetch(`${API_BASE}/api/projects/${projId}`, { method: 'DELETE', headers })
  // uiState notesView 开态键兜底归位（P-20261112-6-S1 同前例）：防开态残留挡后续 spec 首页入口
  await clearNotesViewUiState(API_BASE)
  try { fs.rmSync(REPO, { recursive: true, force: true }) } catch { /* 占用忽略 */ }
})

test('慢 PUT（响应延迟 2500ms）下连续输入含停顿与失焦：零冲突条、零全局红 toast、同篇至多一发在途、末态落盘一致', async ({ page }) => {
  await purgeAllGlobal() // 空库 → default 占位篇（无基准首写）

  await fixedLocale(page)
  await gotoAndUnlock(page, `${API_BASE}/`)
  await closeNotesOverlayIfOpen(page)
  await projectCardByName(page, PROJ).click()
  await page.waitForURL('**/project')
  // 时延取 2500ms：续写后的防抖定时器（+800ms）确定落在 PUT #1 响应到达之前——
  // trailing 登记路径的时序余量 >1s，不随机器负载翻成「先收口再直发」
  const lane = await delayNotePuts(page, 2500)
  const consoleErrors = collectConsoleErrors(page)
  const panel = await openNotesPanel(page)
  const editor = panel.locator('[data-testid="notes-editor"]')
  const conflictBar = panel.locator('[data-testid="notes-conflict"]')
  await expect(editor).toBeVisible({ timeout: 8000 })

  // 连打（防抖窗内不断重排定时器）→ 停顿让防抖到期：PUT #1 发出、响应在路上（2500ms）
  await editor.click()
  await editor.pressSequentially('车道连续输入第一段', { delay: 40 })
  await expect.poll(() => lane.puts.length, { timeout: 5000 }).toBe(1)
  const firstInflightAt = lane.puts.length

  // PUT #1 在途期间续写：新防抖定时器在响应到达前到期（原实现在此直发携旧基准的
  // 第二发 → 必 409），再失焦（@blur → flushSave）——两路触发都只能登记 trailing
  await editor.pressSequentially('在途续写第二段', { delay: 40 })
  await panel.locator('.nph-title').click() // textarea 失焦
  expect(lane.puts.length).toBe(firstInflightAt) // 在途中零新请求
  await expect.poll(() => lane.puts.length, { timeout: 6000 }).toBe(2) // PUT #1 响应到达 → 补发唯一一发
  await lane.settle()

  // 补发携已刷新基准（首发是占位首写无基准）与本地最新正文
  expect(lane.puts[0]?.body.baseUpdatedAt).toBeUndefined()
  expect(typeof lane.puts[1]?.body.baseUpdatedAt).toBe('string')
  expect(lane.puts[1]?.body.baseUpdatedAt).not.toBe('')
  expect(lane.puts[1]?.body.content).toBe('车道连续输入第一段在途续写第二段')
  // 两次触发（防抖到期 + 失焦）收敛为一发：没有第三发
  expect(lane.puts.length).toBe(2)

  // 继续写作到收尾：末态正文落盘一致
  await editor.click()
  await editor.pressSequentially('尾段', { delay: 40 })
  await expect.poll(() => apiContent('default'), { timeout: 10000 }).toBe('车道连续输入第一段在途续写第二段尾段')
  await lane.settle()

  expect(lane.puts.every(p => p.status === 200)).toBe(true) // 零 409
  expect(lane.state.maxInflight).toBe(1) // 车道串行：同篇任一时刻至多一发在途
  await expect(conflictBar).toHaveCount(0)
  await expect(conflictToasts(page)).toHaveCount(0)
  await expect(editor).toHaveValue('车道连续输入第一段在途续写第二段尾段')
  expect(consoleErrors.filter(t => t.includes('[API Error]'))).toEqual([])
})

test('真冲突注入：冲突条悬浮出现且 textarea 几何不变、无全局红 toast；裁决后迟到 409 不重挂', async ({ page }) => {
  await purgeAllGlobal()
  const id = await apiCreate('冲突篇', 'v1')

  await fixedLocale(page)
  await gotoAndUnlock(page, `${API_BASE}/`)
  await closeNotesOverlayIfOpen(page)
  await projectCardByName(page, PROJ).click()
  await page.waitForURL('**/project')
  const lane = await delayNotePuts(page, 1500) // 让「迟到 409」确定性落在裁决点击之后
  const consoleErrors = collectConsoleErrors(page)
  const panel = await openNotesPanel(page)
  const editor = panel.locator('[data-testid="notes-editor"]')
  const conflictBar = panel.locator('[data-testid="notes-conflict"]')
  await panel.locator(`[data-testid="notes-tab-${id}"]`).click()
  await expect(editor).toHaveValue('v1', { timeout: 8000 })
  const boxBefore = await editor.boundingBox()

  // 本地编辑（dirty 防抖窗内）+ 他端异写 → 防抖落盘撞真冲突（异内容替换）
  await editor.click()
  await editor.pressSequentially('本地编辑', { delay: 40 })
  await fetch(`${API_BASE}/api/notes/${id}`, {
    method: 'PUT', headers, body: JSON.stringify({ content: 'server v2 by other device' }),
  })
  await expect(conflictBar).toBeVisible({ timeout: 10000 })

  // S5 悬浮：编辑区几何零变化（原流式块每现一次编辑区整体下跳一行高）
  const boxConflict = await editor.boundingBox()
  expect(nearly(boxConflict?.x, boxBefore?.x)).toBe(true)
  expect(nearly(boxConflict?.y, boxBefore?.y)).toBe(true)
  expect(nearly(boxConflict?.width, boxBefore?.width)).toBe(true)
  expect(nearly(boxConflict?.height, boxBefore?.height)).toBe(true)
  await expect(conflictBar).toHaveCSS('position', 'absolute')
  await expect(conflictBar.locator('..')).toHaveClass(/np-editor-area/) // 挂在编辑区内贴顶
  const areaBox = await panel.locator('.np-editor-area').boundingBox()
  const barBox = await conflictBar.boundingBox()
  expect(nearly(barBox?.y, areaBox?.y)).toBe(true)
  // 三动作 data-testid 与外观锚不变
  for (const tid of ['notes-conflict-overwrite', 'notes-conflict-load', 'notes-conflict-saveas']) {
    await expect(panel.locator(`[data-testid="${tid}"]`)).toBeVisible()
  }

  // S4：409 的用户面完全由引擎自处置——全局红 toast 与拦截器 console.error 不再叠出
  await expect(conflictToasts(page)).toHaveCount(0)
  await page.waitForTimeout(600)
  await expect(conflictToasts(page)).toHaveCount(0)
  expect(consoleErrors.filter(t => t.includes('[API Error]'))).toEqual([])
  await expect(editor).toHaveValue('v1本地编辑') // 冲突挂起不撤编辑面

  // 挂起期间续写 → 防抖重试 PUT 在途（必 409）→ 裁决「用我的覆盖」：迟到 409 被令牌
  // 守卫丢弃，不重挂已完成的裁决
  const putsBeforeRetry = lane.puts.length
  await editor.pressSequentially('续', { delay: 40 })
  await expect.poll(() => lane.puts.length, { timeout: 6000 }).toBeGreaterThan(putsBeforeRetry) // 重试已发出（在途）
  await panel.locator('[data-testid="notes-conflict-overwrite"]').click()
  await expect(conflictBar).toBeHidden()
  await lane.settle() // 迟到响应全部送达
  await page.waitForTimeout(1200) // 再观察 1.2s：钉住「即时 toBeHidden 通过、迟到重挂」缺口
  expect(await conflictBar.count()).toBe(0)
  await expect(conflictToasts(page)).toHaveCount(0)
  await expect.poll(() => apiContent(id), { timeout: 8000 }).toBe('v1本地编辑续')
  // 冲突条消失同样不推挤编辑区
  const boxAfter = await editor.boundingBox()
  expect(nearly(boxAfter?.y, boxBefore?.y)).toBe(true)
  expect(nearly(boxAfter?.height, boxBefore?.height)).toBe(true)
})

test('慢 PUT（5000ms）下 Ctrl+S 命名追问不迟到（等待封顶 1.5s），改名挂到在途链之后只补发一发', async ({ page }) => {
  test.setTimeout(60000)
  await purgeAllGlobal() // 空库 → default 占位篇（无标题 → Ctrl+S 触发命名追问）

  await fixedLocale(page)
  await gotoAndUnlock(page, `${API_BASE}/`)
  await closeNotesOverlayIfOpen(page)
  await projectCardByName(page, PROJ).click()
  await page.waitForURL('**/project')
  const lane = await delayNotePuts(page, 5000)
  const panel = await openNotesPanel(page)
  const editor = panel.locator('[data-testid="notes-editor"]')
  await expect(editor).toBeVisible({ timeout: 8000 })

  await editor.click()
  await editor.pressSequentially('车道德标题追问用例', { delay: 40 })
  // 防抖窗内 Ctrl+S：flushSave 发出 PUT（响应 5000ms 后才到）——等待封顶 1.5s 放行
  const pressedAt = Date.now()
  await editor.press('Control+s')
  const dlgInput = page.locator('.n-dialog input')
  await expect(dlgInput).toBeVisible({ timeout: 8000 })
  const promptDelay = Date.now() - pressedAt
  expect(promptDelay).toBeLessThan(4000) // 无封顶要等 PUT 响应 ≥5000ms 才追问
  await expect(dlgInput).toHaveValue('车道德标题追问用例') // 预填正文首行建议

  // 确认命名：renameNote 挂到在途链之后，与首发合并——只补发一发（携标题与刷新后基准）
  await dlgInput.fill('车道命名篇')
  await page.locator('.n-dialog__action button').filter({ hasText: '确认' }).click()
  await expect.poll(async () => (await globalList()).some(n => n.title === '车道命名篇'), { timeout: 20000 }).toBe(true)
  await lane.settle()
  const notePuts = lane.puts.filter(p => p.url.endsWith('/notes/default'))
  expect(notePuts.length).toBe(2)
  expect(notePuts[0]?.body.title).toBeUndefined()
  expect(notePuts[1]?.body).toMatchObject({ content: '车道德标题追问用例', title: '车道命名篇' })
  expect(typeof notePuts[1]?.body.baseUpdatedAt).toBe('string')
  expect(notePuts.every(p => p.status === 200)).toBe(true)
  expect(lane.state.maxInflight).toBe(1)
  await expect(panel.locator('[data-testid="notes-conflict"]')).toHaveCount(0)
  await expect(editor).toHaveValue('车道德标题追问用例')
})
