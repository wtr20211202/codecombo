import { test, expect, type Page } from '@playwright/test'
import { DEFAULT_PASSWORD, fixedLocale, gotoAndUnlock } from '../../tests/helpers'
import { API_BASE } from '../../tests/api-base'

/**
 * 全局笔记空标题篇序号 E2E（P-20261210-1）：多篇「无标题笔记」tab/侧栏带服务端
 * 持久 seq 区分——连建三篇显示 1/2/3；命名释放后新建复用序号 1；en locale 同构
 * 'Untitled note N'；多标签页 notes.updated 重拉后另一页 tab 同步带号。
 * 服务端分配/释放/软删占号/回填语义由 store 层单测钉（notesmulti_test.go），
 * 本 spec 钉展示链路（notesMeta 白名单 → toMeta/applySaved → displayNoteTitle）。
 */

let headers = { 'Content-Type': 'application/json' }

async function unlockHeaders(): Promise<Record<string, string>> {
  const res = await fetch(`${API_BASE}/api/lock/unlock`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password: DEFAULT_PASSWORD }),
  })
  const token = ((await res.json()) as { token?: string }).token || ''
  return { 'Content-Type': 'application/json', 'X-Lock-Token': token }
}

interface NoteMeta { id: string; title: string; untitledSeq?: number; updatedAt: string }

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

/** 首页打开笔记 overlay（与 notes-view.spec 同链）：前用例经 uiState 持久化的
 *  开态恢复会让 overlay 已在屏——幂等处理（已在屏跳过点击，恢复态挂载即拉清单） */
async function openNotesOverlay(page: Page) {
  const overlay = page.locator('[data-testid="notes-home-overlay"]')
  if (!(await overlay.isVisible().catch(() => false))) {
    await page.locator('[data-testid="home-notes"]').click()
  }
  await expect(overlay).toBeVisible({ timeout: 8000 })
  return overlay.locator('[data-testid="notes-panel"]')
}

/** tab 条文本快照（updatedAt 降序 = DOM 序；空标题篇应携「无标题笔记 N」缀号）。
 *  不等可见（expect.poll 轮询语义：未渲染返回 [] 继续重试） */
async function tabTitles(panel: ReturnType<Page['locator']>): Promise<string[]> {
  return panel.locator('[data-testid^="notes-tab-"] .np-tab-title').allTextContents()
}

test.beforeAll(async () => {
  headers = await unlockHeaders()
  await purgeAllGlobal()
  // notesView 开态清场（notes-view.spec 同款）：跨 run 残留开态会按主区互斥收掉
  // 刚开的笔记 overlay
  await fetch(`${API_BASE}/api/ui-state`, {
    method: 'PUT', headers, body: JSON.stringify({ local: { notesView: null } }),
  })
})

test.afterAll(async () => {
  headers = await unlockHeaders()
  await purgeAllGlobal()
  await fetch(`${API_BASE}/api/ui-state`, {
    method: 'PUT', headers, body: JSON.stringify({ local: { notesView: null } }),
  })
})

test('连建三篇空标题：tab 与侧栏带号 1/2/3（zh）→ 命名释放后新建复用序号 1', async ({ page }) => {
  await fixedLocale(page, 'zh-CN')
  await gotoAndUnlock(page, `${API_BASE}/`)

  const panel = await openNotesOverlay(page)
  const createBtn = panel.locator('[data-testid="notes-create-quick"]')

  // 连建三篇空标题篇（建即激活进编辑）：tab 条应显示 1/2/3——全新建序递增
  await createBtn.click()
  await createBtn.click()
  await createBtn.click()
  // 建篇 unshift 进清单首位，DOM 序 = 建序倒序：[第三篇3, 第二篇2, 第一篇1]
  await expect.poll(() => tabTitles(panel), { timeout: 8000 }).toEqual([
    '无标题笔记 3', '无标题笔记 2', '无标题笔记 1',
  ])

  // 侧栏清单行同源带号
  const sideTitles = panel.locator('[data-testid="notes-list-item"] .np-note-title')
  await expect(sideTitles.filter({ hasText: '无标题笔记 2' })).toHaveCount(1)

  // 命名「无标题笔记 1」那篇（tab 双击 → promptDialog）：序号即释放
  const seq1Tab = panel.locator('[data-testid^="notes-tab-"]').filter({ hasText: '无标题笔记 1' })
  await seq1Tab.dblclick()
  const dlgInput = page.locator('.n-dialog input')
  await expect(dlgInput).toBeVisible({ timeout: 4000 })
  await dlgInput.fill('命名释放篇')
  await page.locator('.n-dialog__action button').filter({ hasText: '确认' }).click()
  await expect(page.locator('.n-dialog')).toHaveCount(0, { timeout: 5000 })
  await expect(panel.locator('[data-testid^="notes-tab-"]').filter({ hasText: '命名释放篇' }))
    .toBeVisible({ timeout: 8000 })

  // 新建复用释放出的最低号 1（服务端持久 seq 最低空闲复用——非按清单序推导）。
  // 序随 updatedAt 降序：改名 PUT 携正文把该篇顶到新建篇之后（新建即最新）
  await createBtn.click()
  await expect.poll(() => tabTitles(panel), { timeout: 8000 }).toEqual([
    '无标题笔记 1', '命名释放篇', '无标题笔记 3', '无标题笔记 2',
  ])
})

test('en locale 同构：Untitled note N（seq 是数据非文案，两语拼接同形）', async ({ page }) => {
  await fixedLocale(page, 'en-US')
  await gotoAndUnlock(page, `${API_BASE}/`)

  const panel = await openNotesOverlay(page)
  await expect(
    panel.locator('[data-testid^="notes-tab-"]').filter({ hasText: 'Untitled note 3' }),
  ).toBeVisible({ timeout: 8000 })
  // 侧栏行同构
  await expect(
    panel.locator('[data-testid="notes-list-item"]').filter({ hasText: 'Untitled note 2' }),
  ).toHaveCount(1)
})

test('多标签页：另一页新建空标题篇，已开页经 notes.updated 重拉后 tab 同步带号', async ({ page, context }) => {
  // 自备起点（前用例留下的篇不影响）：清空后 API 播两篇空标题
  headers = await unlockHeaders()
  await purgeAllGlobal()
  for (const c of ['seed-a', 'seed-b']) {
    const res = await fetch(`${API_BASE}/api/notes`, {
      method: 'POST', headers, body: JSON.stringify({ title: '', content: c }),
    })
    expect(res.status).toBe(201)
  }

  await fixedLocale(page, 'zh-CN')
  await gotoAndUnlock(page, `${API_BASE}/`)
  const panelA = await openNotesOverlay(page)
  // 起点两篇：tab 带 2/1
  await expect.poll(() => tabTitles(panelA), { timeout: 8000 }).toEqual(['无标题笔记 2', '无标题笔记 1'])

  // 同 context 第二页（共享锁 cookie）：打开笔记面板新建第三篇
  const pageB = await context.newPage()
  await fixedLocale(pageB, 'zh-CN')
  await gotoAndUnlock(pageB, `${API_BASE}/`)
  const panelB = await openNotesOverlay(pageB)
  await panelB.locator('[data-testid="notes-create-quick"]').click()
  await expect.poll(() => tabTitles(panelB), { timeout: 8000 }).toEqual([
    '无标题笔记 3', '无标题笔记 2', '无标题笔记 1',
  ])
  await pageB.close()

  // 页 A 未做任何操作：广播触发既有重拉链路，tab 面同步出现带号新篇（持久 seq
  // 跨端一致——动态推导口径做不到的另一页一致性就在这里钉）
  await expect.poll(() => tabTitles(panelA), { timeout: 10000 }).toEqual([
    '无标题笔记 3', '无标题笔记 2', '无标题笔记 1',
  ])
})
