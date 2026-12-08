import { test, expect, type Page } from '@playwright/test'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { execFileSync } from 'node:child_process'
import { DEFAULT_PASSWORD, fixedLocale, gotoAndUnlock, projectCardByName } from '../../tests/helpers'
import { API_BASE } from '../../tests/api-base'
import { serverPath } from '../../tests/dualpath'

/**
 * 笔记真冲突自动合并 E2E（P-20261205-2）：剩余 409 是「真有人改了正文」，其中外部
 * 纯尾追加（agent 沉淀节/另一标签页追加）与本地编辑结构不相交——严格尾追加三方
 * 合并无感收编，不再逼人二选一。
 *   1. dirty 期间经 API 尾追加一节 → 无冲突条、编辑面为合并正文、光标偏移不变、
 *      续写不粘连、服务端落盘一致；「已自动合并」info 提示 5s 内消散
 *   2. IME 合成期注入 → 合并暂缓落面（中文输入不被打断），合成结束立即落面并续存
 *   3. 外部整体替换 → 不可合并仍挂冲突条（存量三动作用例的回归锚）
 *   4. 双 context 同篇：一页保存、另一页切回续写，零冲突条、落盘一致；
 *      回前台新鲜度自检（visibilitychange → quiet 清单保鲜）接线在位
 * 自备临时仓库与项目，afterAll 清理（范式与 notes-global.spec 对称）。
 */

const REPO = path.join(os.tmpdir(), 'sc-e2e-notes-auto-merge')
const PROJ = 'e2e-notes-auto-merge'

let projId = ''
let headers = { 'Content-Type': 'application/json' }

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
  fs.writeFileSync(path.join(dir, 'README.md'), '# notes-auto-merge e2e\n')
  git(dir, ['add', '.'])
  git(dir, ['commit', '-m', 'root: 笔记自动合并基线'])
}

interface NoteMeta { id: string; title: string; updatedAt: string; size: number }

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

/** 外部直写（不经面板；不携 X-Notes-Origin——面板按外部更新处理） */
async function apiWrite(id: string, content: string): Promise<void> {
  const res = await fetch(`${API_BASE}/api/notes/${id}`, {
    method: 'PUT', headers, body: JSON.stringify({ content }),
  })
  expect(res.status).toBe(200)
}

test.beforeAll(async () => {
  try { fs.rmSync(REPO, { recursive: true, force: true }) } catch { /* 残留忽略 */ }
  makeRepo(REPO)
  headers = await unlockHeaders()
  const stale = (await (await fetch(`${API_BASE}/api/projects`, { headers })).json()) as { data?: { id: string; name: string }[] }
  for (const p of stale.data ?? []) {
    if (p.name === PROJ) await fetch(`${API_BASE}/api/projects/${p.id}`, { method: 'DELETE', headers })
  }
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
  // uiState notesView 开态键兜底归位（notes-view afterAll 同款机制：用例异常中断
  // 留下的开态残留会跨 spec 恢复出首页 overlay 挡住 project-card 点击）
  await fetch(`${API_BASE}/api/ui-state`, {
    method: 'PUT', headers, body: JSON.stringify({ local: { notesView: null } }),
  })
  if (projId) {
    await fetch(`${API_BASE}/api/projects/${projId}`, { method: 'DELETE', headers })
  }
  try { fs.rmSync(REPO, { recursive: true, force: true }) } catch { /* 占用忽略 */ }
})

/** 项目页打开笔记独立视图（rail toggle 语义：未开才点，点后不可见再点一次） */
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

/** 进入项目并打开笔记面板，点开指定篇（GET 真值带入编辑面与基准） */
async function openNote(page: Page, id: string) {
  await fixedLocale(page)
  await gotoAndUnlock(page, `${API_BASE}/`)
  await projectCardByName(page, PROJ).click()
  await page.waitForURL('**/project')
  const panel = await openNotesPanel(page)
  const editor = panel.locator('[data-testid="notes-editor"]')
  await panel.locator(`[data-testid="notes-tab-${id}"]`).click()
  await expect(editor).toBeVisible({ timeout: 8000 })
  return { panel, editor }
}

/** 光标读数（textarea selectionStart，UTF-16 码元偏移） */
async function cursorOf(editor: ReturnType<Page['locator']>): Promise<number> {
  return editor.evaluate(el => (el as HTMLTextAreaElement).selectionStart)
}

/** 合成段事件（textarea 上 dispatch——引擎暂缓判定只认 compositionstart→end 旗标） */
function dispatchComposition(editor: ReturnType<Page['locator']>, type: 'compositionstart' | 'compositionend') {
  return editor.evaluate((el, t) => el.dispatchEvent(new CompositionEvent(t, { data: '' })), type)
}

test('dirty 期间外部尾追加一节：无冲突条、合并正文落面、光标偏移不变、续写不粘连、落盘一致、info 提示 5s 内消散', async ({ page }) => {
  await purgeAllGlobal()
  const id = await apiCreate('自动合并篇', '基线内容一二三四五')

  const { panel, editor } = await openNote(page, id)
  await expect(editor).toHaveValue('基线内容一二三四五', { timeout: 8000 })
  await editor.click()
  await editor.evaluate(el => (el as HTMLTextAreaElement).setSelectionRange(4, 4)) // 光标钉在「一」前
  await editor.pressSequentially('XY', { delay: 60 }) // 本地编辑（dirty，防抖窗内），光标 4→6

  // 外部（agent 沉淀节形态）在祖先正文上尾追加：dirty 期间落库，防抖 PUT 必撞 409
  await apiWrite(id, '基线内容一二三四五\n\n## 外部追加节')

  // ── 无冲突条、编辑面为合并正文、光标偏移不变（合并只在光标之后追加、前缀不变）──
  await expect(panel.locator('[data-testid="notes-conflict"]')).toHaveCount(0, { timeout: 10000 })
  await expect(editor).toHaveValue('基线内容XY一二三四五\n\n## 外部追加节', { timeout: 8000 })
  await expect.poll(() => cursorOf(editor), { timeout: 4000 }).toBe(6)

  // ── 续写不粘连：光标处输入落编辑面原位，不与追加节粘连 ──
  await editor.pressSequentially('续', { delay: 40 })
  await expect(editor).toHaveValue('基线内容XY续一二三四五\n\n## 外部追加节', { timeout: 4000 })

  // ── 服务端落盘一致（合并正文随后续防抖落库）──
  await expect.poll(() => apiContent(id), { timeout: 8000 })
    .toBe('基线内容XY续一二三四五\n\n## 外部追加节')
  await expect(panel.locator('[data-testid="notes-conflict"]')).toHaveCount(0)

  // ── info 提示出现且 5s 内消散（合并属程序化换值，提示让「正文多了一段」有解释）──
  const toast = page.locator('.n-message').filter({ hasText: '已自动合并外部追加的内容' })
  await expect(toast.first()).toBeVisible({ timeout: 4000 })
  await expect(toast.first()).toBeHidden({ timeout: 5500 })
})

test('IME 合成期注入：合并暂缓落面（零冲突条、编辑面不动），合成结束立即落面并续存落盘', async ({ page }) => {
  await purgeAllGlobal()
  const id = await apiCreate('合成篇', '基线内容')

  const { panel, editor } = await openNote(page, id)
  await expect(editor).toHaveValue('基线内容', { timeout: 8000 })
  await editor.click()
  await editor.pressSequentially('本地草稿', { delay: 40 }) // dirty
  await dispatchComposition(editor, 'compositionstart') // 进入合成段（中文输入形态）

  // 合成期间外部尾追加落库 → 防抖 PUT 撞 409 → 第三判登记暂缓（held）
  await apiWrite(id, '基线内容\n\n## 外部追加节')
  await page.waitForTimeout(1500) // 防抖窗 + 409 往返 + 第三判处理窗

  // 暂缓面：零冲突条、编辑面与合成文字原样（不被程序化换值打断）
  await expect(panel.locator('[data-testid="notes-conflict"]')).toHaveCount(0)
  await editor.pressSequentially('续写', { delay: 40 }) // 合成段内继续输入（contents 跟随、不排防抖）
  await expect(editor).toHaveValue('基线内容本地草稿续写')
  await page.waitForTimeout(600)
  await expect(editor).toHaveValue('基线内容本地草稿续写') // 合并未落面
  await expect(panel.locator('[data-testid="notes-conflict"]')).toHaveCount(0)

  // 合成结束：立即落面（含合成提交的全部文字）并续存落盘
  await dispatchComposition(editor, 'compositionend')
  await expect(editor).toHaveValue('基线内容本地草稿续写\n\n## 外部追加节', { timeout: 8000 })
  await expect.poll(() => apiContent(id), { timeout: 8000 })
    .toBe('基线内容本地草稿续写\n\n## 外部追加节')
  await expect(panel.locator('[data-testid="notes-conflict"]')).toHaveCount(0)
})

test('外部整体替换：合并返回 null 仍挂冲突条（三动作裁决回归锚），编辑面原样', async ({ page }) => {
  await purgeAllGlobal()
  const id = await apiCreate('替换篇', 'v1')

  const { panel, editor } = await openNote(page, id)
  await expect(editor).toHaveValue('v1', { timeout: 8000 })
  await editor.click()
  await editor.pressSequentially('本地编辑', { delay: 40 }) // dirty（防抖窗内）
  await apiWrite(id, 'server v2 全新内容') // 外部整体替换（与祖先无前缀关系——不可合并）

  await expect(panel.locator('[data-testid="notes-conflict"]')).toBeVisible({ timeout: 8000 })
  await expect(editor).toHaveValue('v1本地编辑') // 冲突挂起不撤编辑面
  // 三动作 data-testid 不变（裁决面原样可用）
  for (const tid of ['notes-conflict-overwrite', 'notes-conflict-load', 'notes-conflict-saveas']) {
    await expect(panel.locator(`[data-testid="${tid}"]`)).toBeVisible()
  }
  await panel.locator('[data-testid="notes-conflict-load"]').click()
  await expect(panel.locator('[data-testid="notes-conflict"]')).toBeHidden({ timeout: 4000 })
  await expect(editor).toHaveValue('server v2 全新内容', { timeout: 8000 })
})

test('双 context 同篇：一页保存另一页切回续写零冲突；回前台新鲜度自检接线在位', async ({ browser }) => {
  await purgeAllGlobal()
  const id = await apiCreate('双窗篇', '共同基线')

  // A 窗与 B 窗各自解锁、进项目、开笔记面板、选同篇
  const contextA = await browser.newContext()
  const contextB = await browser.newContext()
  const pageA = await contextA.newPage()
  const pageB = await contextB.newPage()
  const { panel: panelA, editor: editorA } = await openNote(pageA, id)
  const { panel: panelB, editor: editorB } = await openNote(pageB, id)
  await expect(editorA).toHaveValue('共同基线', { timeout: 8000 })
  await expect(editorB).toHaveValue('共同基线', { timeout: 8000 })

  // A 窗编辑落盘（防抖自动保存）
  await editorA.click()
  await editorA.press('End')
  await editorA.pressSequentially('A 窗续写', { delay: 40 })
  await expect.poll(() => apiContent(id), { timeout: 8000 }).toBe('共同基线A 窗续写')

  // B 窗经 notes.updated 事件链无扰换装（idle → 重读），随后续写零冲突
  await expect(editorB).toHaveValue('共同基线A 窗续写', { timeout: 8000 })
  await editorB.click()
  await editorB.press('End')
  await editorB.pressSequentially('B 窗续写', { delay: 40 })
  await expect.poll(() => apiContent(id), { timeout: 8000 }).toBe('共同基线A 窗续写B 窗续写')
  await expect(panelB.locator('[data-testid="notes-conflict"]')).toHaveCount(0)
  // A 窗亦零冲突（B 落盘广播 → A idle 换装跟随）
  await expect(editorA).toHaveValue('共同基线A 窗续写B 窗续写', { timeout: 8000 })
  await expect(panelA.locator('[data-testid="notes-conflict"]')).toHaveCount(0)

  // 回前台新鲜度自检（P-20261205-2 S4）：visibilitychange→visible 入口直调引擎
  // onExternalUpdate（quiet 清单保鲜）。合成事件立即触发（页面本就 visible——
  // 只验接线在位与保鲜动作发生，真实冻结期错帧场景由面板 hidden 分支对称覆盖）
  let listGets = 0
  pageB.on('request', (req) => {
    // 清单 GET（/api/notes 无尾路径）计数——单篇 GET/PUT 不计
    try { if (req.method() === 'GET' && new URL(req.url()).pathname === '/api/notes') listGets++ } catch { /* 非 http(s) URL 忽略 */ }
  })
  await editorB.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await expect.poll(() => listGets, { timeout: 4000 }).toBeGreaterThan(0)
  await expect(panelB.locator('[data-testid="notes-conflict"]')).toHaveCount(0)

  await contextA.close()
  await contextB.close()
})
