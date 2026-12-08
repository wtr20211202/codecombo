import fs from 'node:fs'
import path from 'node:path'
import { spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { test, expect, type APIRequestContext, type Page } from '@playwright/test'
import { DEFAULT_PASSWORD, fixedLocale, gotoAndUnlock, projectCardByName } from '../../tests/helpers'
import { API_BASE } from '../../tests/api-base'

/**
 * 终端「长期放置切回无响应」修复 E2E（P-20261203-3，协议模拟取证+修复验证）：
 *
 * 真实「长放置」时序（浏览器冻结/整机睡眠）离线不可得，本 spec 按任务书走
 * 开发者协议模拟路径，两个可控根因面各钉一例：
 *
 * 用例 1（嫌疑 A：LRU 驱逐重挂恢复的焦点链断裂）——预算 K=4 下 6 会话触发
 *   驱逐，切回被逐 tab 走 IO→connect 重挂链；断言「免点击」输入链：
 *   重挂恢复后 xterm textarea 自动回焦（selectTab 的 nextTick focus 在实例
 *   不在场的窗口期永远落空——IO 重挂晚于 nextTick，恢复链无人补焦），用户
 *   切 tab 直接键入回显可达。修复前：焦点留在 tab 按钮，键入落空（取证）。
 *
 * 用例 2（嫌疑 B：终端自管 WS 缺可见性/网络唤醒恢复）——对照
 *   useWebSocketBase.handleRecovery（visibilitychange/online 立即重连）语义，
 *   终端自管循环此前只有 window focus 兜底（同窗口切 tab 的浏览器不触发
 *   focus）。协议模拟「长放置期间实例重启」：真重启实例（deploy-restart-sweep
 *   同款 detached helper）——WS 随进程死亡，重连 5 轮全撞实例停机 → failed
 *   浮层；实例回身后仅派发 visibilitychange→visible（不 focus），断言重连
 *   立即被触发（failed 浮层让位 + 新建 WS 可观测）；hidden 派发不误触发
 *   （门控）。修复前：failed 浮层滞留（取证）。Windows 本地 native 会话不跨
 *   重启恢复（server/terminal/recover.go 为 tmux/Linux 面），重连撞 404 回落
 *   disconnected 退避态属预期——断言的是「唤醒即重连」触发本身。
 *
 * 证据边界：claude CLI TUI 自身长空闲态（嫌疑 C）非本产品代码，协议层不可
 * 模拟，修复后残余形态由 pane「重试/立即重连」浮层与「刷新内容」按钮自救。
 * 取证副产品（实测）：服务端会话死亡（DELETE）不主动关闭已附着 WS——幸存
 * pane 的连接僵在 OPEN 直到客户端发输入才被服务端收线，画面常驻无提示。
 */

const BASE = API_BASE
const TS = Date.now()
const NAMES = [1, 2, 3, 4, 5, 6].map(n => `sc-idle-${n}-${TS}`)

interface SessionRow { id: string; kind?: string; projectId?: string; name?: string }

async function unlockHeaders(request: APIRequestContext): Promise<Record<string, string>> {
  const res = await request.post(`${BASE}/api/lock/unlock`, { data: { password: DEFAULT_PASSWORD } })
  const token = ((await res.json()) as { token?: string }).token || ''
  return { 'Content-Type': 'application/json', 'X-Lock-Token': token }
}

async function listSessions(request: APIRequestContext): Promise<SessionRow[]> {
  const res = await request.get(`${BASE}/api/terminals`, { headers: await unlockHeaders(request) })
  return ((await res.json()) as { data?: SessionRow[] }).data || []
}

async function deleteSession(request: APIRequestContext, id: string): Promise<void> {
  await request.delete(`${BASE}/api/terminals/${id}`, { headers: await unlockHeaders(request) })
}

async function writeInput(request: APIRequestContext, id: string, data: string): Promise<void> {
  const res = await request.post(`${BASE}/api/terminals/broadcast-write`, {
    headers: await unlockHeaders(request),
    data: { ids: [id], data },
  })
  expect(res.ok()).toBeTruthy()
}

async function openProjectTerminal(page: Page): Promise<string> {
  await fixedLocale(page)
  await gotoAndUnlock(page, `${BASE}/`)
  const projRes = await page.request.get(`${BASE}/api/projects`, { headers: await unlockHeaders(page.request) })
  const proj = ((await projRes.json()) as { data?: Array<{ id: string; name: string }> }).data
    ?.find(x => x.name === 'simple-coding')
  expect(proj, 'simple-coding 项目应已播种').toBeTruthy()
  await projectCardByName(page, 'simple-coding').first().click()
  await page.waitForURL('**/project')
  for (let i = 0; i < 3; i++) {
    if (await page.locator('.term-toolbar').isVisible().catch(() => false)) break
    await page.locator('[data-testid="rail-terminal"]').click()
    await page.waitForTimeout(600)
  }
  return proj!.id
}

/** 某会话 pane 容器内当前挂着的 xterm 实例数（0 = 已被 LRU 释放） */
function paneScreen(page: Page, id: string) {
  return page.locator(`.term-tab-content[data-tab-id="${id}"] .xterm-screen`)
}

/** 当前键盘焦点所在 pane（.term-tab-content 的 data-tab-id；不在任何 pane 内为 null） */
function focusedPaneId(page: Page) {
  return page.evaluate(() => {
    const el = document.activeElement as HTMLElement | null
    if (!el) return null
    const pane = el.closest('.term-tab-content')
    return pane ? pane.getAttribute('data-tab-id') : null
  })
}

/** 协议模拟「浏览器从隐藏态唤醒」：仅派发事件，不制造 window focus——
 *  同窗口切回 tab 的浏览器（部分内核）不触发 focus 的形态 */
async function dispatchVisibility(page: Page, state: 'visible' | 'hidden'): Promise<void> {
  await page.evaluate((s) => {
    Object.defineProperty(document, 'visibilityState', { value: s, configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
  }, state)
}

test('LRU 驱逐重挂恢复后免点击焦点链完整（切回即键入）', async ({ page, request }) => {
  test.setTimeout(240_000)
  const projId = await openProjectTerminal(page)

  // 归一化：清掉本 spec 同名遗留 + 项目下全部 shell 会话（xterm-screen 计数
  // 断言要求面板内只有本 spec 的会话）
  for (const s of await listSessions(request)) {
    if (s.kind === 'shell' && (s.projectId === projId || NAMES.includes(s.name || ''))) {
      await deleteSession(request, s.id!)
    }
  }

  for (const name of NAMES) {
    await request.post(`${BASE}/api/terminals`, { headers: await unlockHeaders(request), data: { projectId: projId, name } })
  }
  const tabs = NAMES.map(name => page.locator('.term-tab').filter({ hasText: name }))
  for (const tab of tabs) await expect(tab).toBeVisible({ timeout: 20_000 })

  const sessions = (await listSessions(request)).filter(s => s.projectId === projId && s.kind === 'shell')
  const idByName = new Map(sessions.map(s => [s.name!, s.id!]))
  const ids = NAMES.map(name => idByName.get(name))
  for (const id of ids) expect(id, '六个会话都应在册').toBeTruthy()

  try {
    // 等预算收敛（K=4）→ 按序激活 1→6（间隔拉开 lastUsed 严格有序）→ 1、2 被逐
    await expect.poll(() => page.locator('.xterm-screen').count(), {
      timeout: 30_000,
      intervals: [1000],
    }).toBe(4)
    for (const tab of tabs) {
      await tab.click()
      await expect(tab).toHaveClass(/is-active/)
      await page.waitForTimeout(900)
    }
    await expect.poll(() => page.locator('.xterm-screen').count(), {
      timeout: 15_000,
      intervals: [1000],
    }).toBe(4)
    expect(await paneScreen(page, ids[0]!).count(), '最久未用的会话 1 应已被逐').toBe(0)

    // 驱逐态数据链存活（headless 管线）：向被逐会话写标记输出，等未读点点亮
    const FIRST = `SC_IDLE_FIRST_${TS}`
    const OK = `SC_IDLE_OK_${TS}`
    await writeInput(request, ids[0]!, `echo ${FIRST}\r`)
    await expect(tabs[0]!.locator('[data-testid="term-tab-unread"]')).toBeVisible({ timeout: 15_000 })

    // 重挂恢复：切回被逐 tab → IO→connect 重挂 + 服务端 scrollback 重放
    await tabs[0]!.click()
    await expect(tabs[0]!).toHaveClass(/is-active/)
    const activeXterm = page.locator('.xterm:visible').last()
    await expect(activeXterm).toContainText(FIRST, { timeout: 20_000 })
    expect(await paneScreen(page, ids[0]!).count(), '切回后实例已重建').toBe(1)

    // 免点击焦点断言（P-20261203-3 修复面）：重挂恢复后键盘焦点必须回到
    // xterm——selectTab 的 nextTick focus 在「实例不在场」窗口落空，恢复链
    // （TerminalPane IO→connect）此前无人补焦
    await expect.poll(() => focusedPaneId(page), {
      timeout: 10_000,
      intervals: [200],
      message: '重挂恢复后键盘焦点应回到被逐 tab 的 xterm（免点击输入链）',
    }).toBe(ids[0]!)

    // 免点击输入链端到端：不点 pane，直接键入 → PTY 回显可达（WS 双向完好）
    await page.keyboard.type(`echo ${OK}`)
    await page.keyboard.press('Enter')
    await expect(activeXterm).toContainText(OK, { timeout: 15_000 })
  } finally {
    for (const id of ids) {
      if (id) await deleteSession(request, id)
    }
  }
})

test('failed 态仅凭 visibilitychange 唤醒即重连（实例重启协议模拟，无 window focus）', async ({ page, request }) => {
  // 实例工件定位与门控（deploy-restart-sweep 同款）：二进制/数据面定位不到、
  // 或数据面 PID 文件端口与 API_BASE 不一致（打错实例会误伤无关实例）则 skip
  const PORT = Number(new URL(BASE).port) || 9999
  const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..')
  function pidPort(dir: string): number {
    try {
      const lines = fs.readFileSync(path.join(dir, 'codecombo.pid'), 'utf-8').trim().split('\n')
      return Number(lines[1]) || 0
    } catch {
      return 0
    }
  }
  const dataDirs: string[] = []
  if (process.env.SC_E2E_DATA_DIR) dataDirs.push(path.resolve(repoRoot, process.env.SC_E2E_DATA_DIR))
  dataDirs.push(path.join(repoRoot, '.e2e-data', `full-${PORT}`))
  dataDirs.push(path.join(repoRoot, '.e2e-data'))
  const dataDir = dataDirs.find(dir => fs.existsSync(path.join(dir, 'codecombo.pid')) && pidPort(dir) === PORT)
  let binary: string | undefined
  for (const name of [`polish-e2e-${PORT}.exe`, `polish-e2e-${PORT}`]) {
    const p = path.join(repoRoot, '.sc-tmp', name)
    if (fs.existsSync(p)) { binary = p; break }
  }
  test.skip(!binary || !dataDir,
    'instance restart simulation needs the e2e instance artifacts ' +
    '(binary under .sc-tmp/, pid file recording the same port); ' +
    `binary=${binary ?? 'none'} dataDir=${dataDir ?? 'none'}`)
  async function restartInstance(bin: string, dir: string): Promise<void> {
    const resultFile = path.join(repoRoot, '.sc-tmp', `idle-recovery-restart-${PORT}.json`)
    fs.rmSync(resultFile, { force: true })
    const helper = path.join(repoRoot, 'web', 'tests', 'restart-instance.mjs')
    const child = spawn(process.execPath, [helper, bin, dir, String(PORT), resultFile], {
      detached: true,
      stdio: 'ignore',
    })
    child.unref()
    const deadline = Date.now() + 150000
    while (Date.now() < deadline) {
      if (fs.existsSync(resultFile)) {
        const r = JSON.parse(fs.readFileSync(resultFile, 'utf-8')) as { ok: boolean; error: string }
        if (!r.ok) throw new Error(`instance restart failed: ${r.error}`)
        return
      }
      await new Promise(r => setTimeout(r, 500))
    }
    throw new Error('restart helper did not report within 150s')
  }

  test.setTimeout(180_000)
  const projId = await openProjectTerminal(page)
  const NAME = `sc-idle-b-${TS}`
  for (const s of await listSessions(request)) {
    if (s.kind === 'shell' && s.name === NAME) await deleteSession(request, s.id!)
  }
  await request.post(`${BASE}/api/terminals`, { headers: await unlockHeaders(request), data: { projectId: projId, name: NAME } })
  const sessions = (await listSessions(request)).filter(s => s.projectId === projId && s.kind === 'shell')
  const id = sessions.find(s => s.name === NAME)?.id
  expect(id, '会话 B 应在册').toBeTruthy()
  const tab = page.locator('.term-tab').filter({ hasText: NAME })
  await expect(tab).toBeVisible({ timeout: 20_000 })
  await tab.click()
  await expect(tab).toHaveClass(/is-active/)
  await expect(page.locator('.xterm:visible').last()).toBeVisible({ timeout: 20_000 })

  // WS 连接计数探针：唤醒重连会新建 WebSocket
  // WS 连接计数探针：只计终端通道（重启会杀掉项目/通知 WS，那些通道的自动
  // 重连与本案无关，混计会淹没终端重连的观测）
  let wsCount = 0
  page.on('websocket', (ws) => { if (ws.url().includes('/ws/terminal/')) wsCount++ })
  await page.waitForTimeout(2000) // 首连稳定后再计基线，排除收敛期抖动

  try {
    // 协议模拟「长放置期间实例重启」：真重启（detached helper，防 Playwright
    // worker 清杀进程树内的孙进程守护）。WS 随进程死亡（TCP RST）→ 客户端
    // onclose → 5 轮指数退避全撞停机实例 → 重连预算耗尽 failed。此前该形态
    // 只能等 window focus 兜底（Chrome 切 tab 才派发）或手动点重试——
    // visibilitychange 无人监听（对照 useWebSocketBase.handleRecovery 语义）
    await restartInstance(binary!, dataDir!)

    const failedOverlay = page.locator('.term-pane-error').filter({ hasText: '后端不可用' })
    await expect(failedOverlay).toBeVisible({ timeout: 60_000 })
    const wsAtFailedSeen = wsCount

    // failed 态静置：确认无自动重连活动（预算耗尽后停滞，等待外部唤醒）
    await page.waitForTimeout(3000)
    expect(wsCount, 'failed 态静置期不应有新 WS 活动').toBe(wsAtFailedSeen)

    // 门控面：hidden 派发不得触发唤醒（只在 visible 恢复）
    await dispatchVisibility(page, 'hidden')
    await page.waitForTimeout(1500)
    await expect(failedOverlay).toBeVisible({ timeout: 1000 })
    expect(wsCount, 'hidden 派发不应触发重连').toBe(wsAtFailedSeen)

    // 唤醒面：仅 visibilitychange→visible（无 window focus）→ 立即重连被触发。
    // 可观测量链：retry 先撤销 failed（浮层消失）→ 新 WS 建立（Windows 本地
    // native 会话不跨重启恢复，握手 404 撞死属预期）→ onclose 回到 disconnected
    // 退避态（文案切换为「连接已断开，正在自动重连…」）
    await dispatchVisibility(page, 'visible')
    await expect(failedOverlay).toBeHidden({ timeout: 10_000 })
    await expect(
      page.locator('.term-pane-error').filter({ hasText: '连接已断开，正在自动重连' }),
    ).toBeVisible({ timeout: 10_000 })
    await expect.poll(() => wsCount, {
      timeout: 10_000,
      intervals: [300],
      message: '唤醒后应观测到新建 WebSocket（重连已触发）',
    }).toBeGreaterThan(wsAtFailedSeen)
  } finally {
    // Windows 本地 native 会话已随重启消亡；兜底清理防 name 复用（Linux tmux
    // 形态下会话存活，须真删）
    for (const s of await listSessions(request)) {
      if (s.name === NAME) await deleteSession(request, s.id!)
    }
  }
})
