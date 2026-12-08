import { test, expect } from '@playwright/test'
import type { Page } from '@playwright/test'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { execFileSync } from 'node:child_process'
import { DEFAULT_PASSWORD, fixedLocale, gotoAndUnlock, projectCardByName } from '../../tests/helpers'
import { API_BASE } from '../../tests/api-base'
import { serverPath } from '../../tests/dualpath'

/**
 * 提交搜索分支档位 + 冲突进出重挂载分支保持 E2E（P-20261130-1，缺陷 A/B 双覆盖）：
 *   ① 左侧分支树选分支 → 搜索框按分支收窄（结果不含其他分支独有提交）→
 *      勾「所有分支」立即重查（M3：非空关键词切档即时反馈）后包含 →
 *      取消勾选回到分支档；
 *   ② 分支选中后经顶栏「拉取」触发真实合并冲突 → ConflictView 挂载
 *      （CommitsPanel 卸载）→「采用我方」解决 → CommitsPanel 重挂载后分支
 *      选择与过滤语义保持（S3 挂载归一守卫：合法外部选中沿用）。
 * 自备 bare origin + 克隆仓（范式同 git-pull-conflict-hint：队友改写同一行构造
 * 分叉冲突；pull.rebase=false 钉死 merge 策略），afterAll 清理。
 */

const WORK = path.join(os.tmpdir(), 'sc-e2e-commit-search-branch-scope')
const BARE = path.join(os.tmpdir(), 'sc-e2e-commit-search-branch-scope-bare')
const SEED = `${BARE}-seed`
const PROJ = 'e2e-commit-search-branch-scope'
const SHARED = 'shared.txt'

const FEATURE_BRANCH = 'feature/scope'

/** 本地 main 分叉点锚（mainnote 提交）：拉取冲突是一次性状态（解决后 origin/main
 *  已并入本地），场景②每次进入前 reset 回该锚保证重试/重跑幂等 */
let divergedMainHash = ''

/** 场景②起点复位：abort 在途合并 + 硬重置到分叉锚（队友推送在 origin 不动） */
function resetToDiverged() {
  try { git(WORK, ['merge', '--abort']) } catch { /* 无在途合并 */ }
  git(WORK, ['reset', '--hard', divergedMainHash])
}

function git(cwd: string, args: string[]) {
  return execFileSync('git', ['-c', 'user.name=e2e', '-c', 'user.email=e2e@test.local', ...args], { cwd, encoding: 'utf8' }).trim()
}

function writeBase(cwd: string, line: string) {
  fs.writeFileSync(path.join(cwd, SHARED), `line: ${line}\n`)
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

/** teammateConflictPush：从 bare clone 种子仓改同一行并推送（模拟队友抢先，构造拉取冲突） */
function teammateConflictPush() {
  fs.rmSync(SEED, { recursive: true, force: true })
  execFileSync('git', ['clone', BARE, SEED], { stdio: 'ignore' })
  writeBase(SEED, 'teammate')
  git(SEED, ['commit', '-am', 'teammate: rewrite shared line'])
  git(SEED, ['push'])
}

test.beforeAll(async () => {
  const headers = await unlockHeaders()
  const stale = await (await fetch(`${API_BASE}/api/projects`, { headers })).json()
  for (const p of ((stale?.data || []) as { id: string; name: string }[])) {
    if (p.name === PROJ) {
      await fetch(`${API_BASE}/api/projects/${p.id}`, { method: 'DELETE', headers })
    }
  }
  for (const dir of [WORK, BARE, SEED]) {
    try { fs.rmSync(dir, { recursive: true, force: true }) } catch { /* 残留忽略 */ }
  }
  execFileSync('git', ['init', '--bare', '-b', 'main', BARE])
  fs.mkdirSync(WORK, { recursive: true })
  execFileSync('git', ['clone', BARE, WORK], { stdio: 'ignore' })
  execFileSync('git', ['config', 'core.autocrlf', 'false'], { cwd: WORK })
  // 分叉拉取钉死 merge 策略（git ≥2.34 无 reconcile 配置时 diverged pull 直接 fatal）
  git(WORK, ['config', 'pull.rebase', 'false'])
  git(WORK, ['config', 'user.name', 'e2e'])
  git(WORK, ['config', 'user.email', 'e2e@test.local'])

  // root（两分支共享基座）→ feature/scope 独有提交
  writeBase(WORK, 'base')
  git(WORK, ['add', '.'])
  git(WORK, ['commit', '-m', 'root: base library'])
  git(WORK, ['push', '-u', 'origin', 'main'])
  git(WORK, ['remote', 'set-url', 'origin', serverPath(BARE)])
  git(WORK, ['checkout', '-b', FEATURE_BRANCH])
  fs.writeFileSync(path.join(WORK, 'feature-scope.txt'), 'feature only\n')
  git(WORK, ['add', '.'])
  git(WORK, ['commit', '-m', 'featscope: only on feature scope'])
  git(WORK, ['checkout', 'main'])

  // main 独有提交，且本地同样改写 shared.txt 同一行（双侧改同一行拉取才冲突，
  // 范式同 git-pull-conflict-hint——仅新增文件的合并是平凡合并到不了冲突态）
  writeBase(WORK, 'local')
  fs.writeFileSync(path.join(WORK, 'main-note.txt'), 'main only\n')
  git(WORK, ['add', '.'])
  git(WORK, ['commit', '-m', 'mainnote: only on main'])
  divergedMainHash = git(WORK, ['rev-parse', 'HEAD'])
  teammateConflictPush()

  const created = await fetch(`${API_BASE}/api/projects`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ name: PROJ, path: serverPath(WORK).replace(/\\/g, '/') }),
  })
  expect(created.status).toBeLessThan(300)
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
  for (const dir of [WORK, BARE, SEED]) {
    try { fs.rmSync(dir, { recursive: true, force: true }) } catch { /* 占用忽略 */ }
  }
  await fetch(`${API_BASE}/api/ui-state`, {
    method: 'PUT',
    headers: { 'X-Lock-Token': token },
    body: JSON.stringify({ local: null }),
  })
})

/** 解锁后延迟弹出的「建议修改默认密码」遮罩会拦后续点击：有界等一次并收起 */
async function dismissPasswordHint(page: Page) {
  const laterBtn = page.getByRole('button', { name: '稍后提醒' })
  try { await laterBtn.click({ timeout: 4500 }) } catch { /* 未弹出（锁定关闭/已加载完），继续 */ }
}

/** 回首页 → 进项目页 → 打开 Git 面板（rail toggle 按 aria-expanded 幂等点击） */
async function enterAndOpenLog(page: Page) {
  await fixedLocale(page)
  await gotoAndUnlock(page, `${API_BASE}/`)
  await dismissPasswordHint(page)
  await projectCardByName(page, PROJ).first().click()
  await page.waitForURL('**/project')
  await dismissPasswordHint(page)
  for (let i = 0; i < 3; i++) {
    if (await page.locator('.commit-item').first().isVisible().catch(() => false)) return
    await page.locator('[data-testid="rail-git"]').click()
    await page.waitForTimeout(600)
  }
  await expect(page.locator('.commit-item').first()).toBeVisible()
}

const SEARCH_BOX = (page: Page) => page.getByPlaceholder('搜索提交…')

/** 左侧分支树选中分支（纯选中不检出）：等提交列表按分支刷新收敛 */
async function selectBranchInTree(page: Page) {
  await page.locator(`.branch-item[title="${FEATURE_BRANCH}"]`).first().click()
  await expect(page.locator('.commit-item').filter({ hasText: 'featscope: only on feature scope' }))
    .toBeVisible({ timeout: 10000 })
}

test('① 分支档搜索：结果不含其他分支独有提交，勾「所有分支」立即重查后包含', async ({ page }) => {
  test.setTimeout(60000)
  await enterAndOpenLog(page)
  await selectBranchInTree(page)

  // main 独有提交在 feature/scope 档搜不到：空态「无匹配提交」
  await SEARCH_BOX(page).fill('mainnote')
  await SEARCH_BOX(page).press('Enter')
  await expect(page.getByText('无匹配提交', { exact: true })).toBeVisible({ timeout: 5000 })
  // 档位注记：来源=当前选中分支
  await expect(page.locator('.search-scope-note')).toHaveText(`分支 ${FEATURE_BRANCH}`, { timeout: 5000 })

  // 勾「所有分支」→ 非空关键词立即重查（M3）：main 独有提交出现在结果中
  // （经 checkbox 容器类定位：全分支档注记与 checkbox 文案同串，文本定位会歧义）
  const allBranchesBox = page.locator('.search-all-branches')
  await allBranchesBox.click()
  await expect(page.locator('.commit-item').filter({ hasText: 'mainnote: only on main' }))
    .toBeVisible({ timeout: 5000 })
  await expect(page.locator('.search-scope-note')).toHaveText('所有分支', { timeout: 5000 })

  // 取消勾选 → 回分支档立即重查：回到无匹配
  await allBranchesBox.click()
  await expect(page.getByText('无匹配提交', { exact: true })).toBeVisible({ timeout: 5000 })

  // 分支档下 feature 独有提交可搜到（正向对照）
  await SEARCH_BOX(page).fill('featscope')
  await SEARCH_BOX(page).press('Enter')
  await expect(page.locator('.commit-item').filter({ hasText: 'featscope: only on feature scope' }))
    .toBeVisible({ timeout: 5000 })
})

test('② 冲突态进出重挂载：分支选择与过滤语义保持', async ({ page }) => {
  test.setTimeout(90000)
  resetToDiverged()
  await enterAndOpenLog(page)
  await selectBranchInTree(page)

  // 顶栏「拉取」必停冲突（队友已改写同一行）：动作 toast「解决冲突」直达
  // （本例底部面板开着，button[title=拉取] 会同时命中底部 Git 工具栏的同 title
  // 按钮——限定顶栏 grouped-btn 形制消歧）
  await page.locator('.grouped-btn[title="拉取"]').click()
  const hintToast = page.locator('.n-message').filter({ hasText: '操作产生了合并冲突' })
  await expect(hintToast).toBeVisible({ timeout: 15000 })
  await hintToast.getByRole('button', { name: '解决冲突' }).click()

  // ConflictView 挂载（CommitsPanel 卸载）：冲突清单可见 + 提交搜索框不在场
  await expect(page.getByText('冲突文件', { exact: true })).toBeVisible({ timeout: 10000 })
  await expect(SEARCH_BOX(page)).not.toBeVisible({ timeout: 5000 })

  // 「采用我方」解决 → 冲突清零 → CommitsPanel 重挂载
  await page.getByRole('button', { name: '采用我方' }).first().click()
  await expect(page.locator('.conflict-banner')).toBeHidden({ timeout: 15000 })
  await expect(SEARCH_BOX(page)).toBeVisible({ timeout: 10000 })

  // 重挂载后分支选择保持（S3 守卫沿用合法外部选中）：下拉显示 feature/scope
  // （filterable n-select 的选中标签在 .n-base-selection-label，filter input 恒空），
  // 提交列表按该分支过滤——feature 独有提交在场、main 独有提交不在场
  await expect(page.locator('.commits-toolbar .n-base-selection-label')).toContainText(FEATURE_BRANCH, { timeout: 10000 })
  await expect(page.locator('.commit-item').filter({ hasText: 'featscope: only on feature scope' }))
    .toBeVisible({ timeout: 10000 })
  await expect(page.locator('.commit-item').filter({ hasText: 'mainnote: only on main' }))
    .toHaveCount(0, { timeout: 5000 })
})
