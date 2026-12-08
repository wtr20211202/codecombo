import { test, expect, type APIRequestContext, type Page } from '@playwright/test'
import { execFile } from 'node:child_process'
import { createHash } from 'node:crypto'
import { DEFAULT_PASSWORD } from '../../tests/helpers'
import { serverIsLinux } from '../../tests/dualpath'
import { API_BASE } from '../../tests/api-base'

/**
 * 终端直播访客画面种子重放（P-20261207-1）E2E——tmux 后端 Windows 不可用，本
 * spec 仅 Linux 服务端形态可跑（WSL 形态 / wsl-e2e 全量；Windows 金态自动跳过）。
 *
 * 立案期缺陷：访客首屏播种用 capture-pane 全量线性转储（裸 LF、无光标上下文），
 * 直灌 convertEol:false 的访客 xterm → 「楼梯错位」（每行从上一行结束列起排），
 * 全屏 TUI 备屏场景覆盖全屏且空闲期无重绘永不自愈。根修后种子 = attach 链语义
 * （历史区线性 CRLF + 备屏 1049 头 + 可视屏线性 CRLF + 真实光标 CUP）。
 *
 * 断言核（立案期复现台架同款）：双场景访客页视口逐行与 `capture-pane -p` 真屏
 * 比对（24/24）+ scrollback 连续性（历史行不被可视屏重放覆写）+ SSE tail 帧的
 * 种子字节形态（CRLF 归一 / 1049 头 / CUP 落位）。访客页 xterm 本身就是
 * convertEol:false 同参解析面（termpage.go scTermOptions），浏览器解析即台架
 * headless xterm 的等价面，另以 SSE 直读钉服务器侧字节形态。
 */

const BASE = API_BASE
const PROJECT_NAME = 'simple-coding'
const TMUX_SOCKET = 'codecombo'

const isWin = process.platform === 'win32'
/** 服务端 tmux 驱动（terminal-server-readonly-gate 同款：跨 WSL 边界经 wsl.exe） */
function runTmux(args: string[]): Promise<{ code: number; out: string }> {
  const file = isWin ? 'wsl.exe' : 'tmux'
  const argv = isWin ? ['-e', 'tmux', '-L', TMUX_SOCKET, ...args] : ['-L', TMUX_SOCKET, ...args]
  return new Promise((resolve) => {
    execFile(file, argv, { timeout: 15000 }, (err, stdout) => {
      const code = err && typeof (err as { code?: number }).code === 'number' ? (err as { code: number }).code : err ? 1 : 0
      resolve({ code, out: stdout })
    })
  })
}

interface ShareRow { token?: string }

async function unlockHeaders(request: APIRequestContext): Promise<Record<string, string>> {
  const res = await request.post(`${BASE}/api/lock/unlock`, { data: { password: DEFAULT_PASSWORD } })
  const token = ((await res.json()) as { token?: string }).token || ''
  return { 'Content-Type': 'application/json', 'X-Lock-Token': token }
}

async function cleanupShares(request: APIRequestContext): Promise<void> {
  const headers = await unlockHeaders(request)
  const res = await request.get(`${BASE}/api/share`, { headers })
  const list = ((await res.json()) as { data?: { token: string }[] }).data || []
  for (const s of list) {
    await request.delete(`${BASE}/api/share/${s.token}`, { headers })
  }
}

async function getProjectId(request: APIRequestContext, headers: Record<string, string>): Promise<string> {
  const res = await request.get(`${BASE}/api/projects`, { headers })
  const projects = ((await res.json()) as { data?: { id: string; name: string }[] }).data || []
  const p = projects.find(x => x.name === PROJECT_NAME)
  if (!p) throw new Error(`project ${PROJECT_NAME} not found`)
  return p.id
}

async function getShareBase(request: APIRequestContext, headers: Record<string, string>): Promise<string> {
  const res = await request.get(`${BASE}/api/share/status`, { headers })
  const status = ((await res.json()) as { data?: { running: boolean; port: number; scheme: string } }).data
  if (!status?.running) throw new Error('share service not running')
  return `${status.scheme || 'http'}://localhost:${status.port}`
}

/** 开一个 tmux（persistent）终端并钉栅格 100×24 */
async function createTerminal(
  request: APIRequestContext, headers: Record<string, string>, projectId: string, name: string,
): Promise<string> {
  const res = await request.post(`${BASE}/api/terminals`, { headers, data: { projectId, name } })
  expect(res.ok()).toBeTruthy()
  const sessionId = ((await res.json()) as { data?: { id?: string } }).data?.id
  if (!sessionId) throw new Error('terminal id missing')
  const rz = await request.put(`${BASE}/api/terminals/${sessionId}/resize`, { headers, data: { cols: 100, rows: 24 } })
  expect(rz.ok()).toBeTruthy()
  return sessionId
}

async function writeLines(
  request: APIRequestContext, headers: Record<string, string>, sessionId: string, lines: string[],
): Promise<void> {
  const res = await request.post(`${BASE}/api/terminals/broadcast-write`, {
    headers, data: { ids: [sessionId], data: lines.map(l => `${l}\r`).join('') },
  })
  expect(res.ok()).toBeTruthy()
}

/**
 * 找到会话对应的 tmux session 名（sc-<sha256(projectId)[:8]>-<rand>，前缀可从
 * projectId 推得；同前缀多会话以 pane 内容含 marker 消歧）
 */
async function findTmuxSession(projectId: string, marker: string): Promise<string> {
  const prefix = 'sc-' + createHash('sha256').update(projectId).digest('hex').slice(0, 8) + '-'
  const listed = await runTmux(['list-sessions', '-F', '#{session_name}'])
  if (listed.code !== 0) throw new Error(`list-sessions failed: ${listed.out}`)
  const candidates = listed.out.split('\n').map(s => s.trim()).filter(s => s.startsWith(prefix))
  for (const name of candidates) {
    const cap = await runTmux(['capture-pane', '-t', name, '-p', '-S', '-2000'])
    if (cap.code === 0 && cap.out.includes(marker)) return name
  }
  throw new Error(`tmux session for project ${projectId} with marker ${marker} not found (candidates: ${candidates.join(',')})`)
}

/** 真屏快照：capture-pane -p 纯文本逐行（右端截齐） */
async function realScreen(tmuxSession: string): Promise<string[]> {
  const cap = await runTmux(['capture-pane', '-t', tmuxSession, '-p'])
  if (cap.code !== 0) throw new Error(`capture-pane failed: ${cap.out}`)
  return cap.out.replace(/\n$/, '').split('\n').map(l => l.replace(/\s+$/, ''))
}

/** 访客页视口逐行（DOM renderer 行，右端截齐） */
async function guestViewportRows(page: Page): Promise<string[]> {
  return page.evaluate(() =>
    Array.from(document.querySelectorAll('.xterm-rows > div'))
      .map(r => (r.textContent || '').replace(/\s+$/, '')),
  )
}

/** 24/24 逐行比对（行数即主机栅格高度——hello 帧先 resize 再解析种子） */
async function expectViewportMatchesRealScreen(page: Page, tmuxSession: string): Promise<void> {
  const real = await realScreen(tmuxSession)
  const rows = await guestViewportRows(page)
  expect(rows.length, 'viewport rows must equal pane height (24/24)').toBe(real.length)
  for (let i = 0; i < real.length; i++) {
    expect(rows[i], `viewport row ${i + 1} mismatch vs capture-pane -p`).toBe(real[i])
  }
}

/** 滚动/follow 恢复后的比对带重试（回滚动画与 follow 交接有百毫秒级时序窗） */
async function expectEventuallyViewportMatches(page: Page, tmuxSession: string): Promise<void> {
  let last: unknown
  for (let attempt = 0; attempt < 5; attempt++) {
    try {
      await expectViewportMatchesRealScreen(page, tmuxSession)
      return
    } catch (e) {
      last = e
      await page.waitForTimeout(800)
    }
  }
  throw last
}

/**
 * SSE 直读 hello+tail（协议面钉种子字节形态）：访客页按 hello 栅格 resize 后
 * 才解析 tail——本断言同时证明帧序（hello 先于 tail）与 tail 载荷形态
 */
async function readHelloAndTail(shareBase: string, token: string): Promise<{ hello: string; tail: string }> {
  const controller = new AbortController()
  const res = await fetch(`${shareBase}/s/${token}/stream`, { signal: controller.signal })
  if (!res.ok) throw new Error(`stream HTTP ${res.status}`)
  const reader = res.body!.getReader()
  const decoder = new TextDecoder()
  let buf = ''
  const deadline = Date.now() + 15_000
  try {
    while (Date.now() < deadline) {
      const tailIdx = buf.indexOf('event: tail')
      if (tailIdx >= 0) {
        const dataIdx = buf.indexOf('data: ', tailIdx) + 'data: '.length
        const endIdx = buf.indexOf('\n', dataIdx)
        const b64 = buf.slice(dataIdx, endIdx === -1 ? undefined : endIdx).trim()
        const helloIdx = buf.indexOf('event: hello')
        const helloData = buf.indexOf('data: ', helloIdx) + 'data: '.length
        const helloEnd = buf.indexOf('\n', helloData)
        return {
          hello: buf.slice(helloData, helloEnd).trim(),
          tail: Buffer.from(b64, 'base64').toString('binary'),
        }
      }
      const { value, done } = await reader.read()
      if (done) break
      buf += decoder.decode(value, { stream: true })
    }
    throw new Error('tail frame not seen within 15s')
  } finally {
    controller.abort()
  }
}

test.describe('share-terminal-live-replay', () => {
  // 种子重放是 tmux（persistent）路径的根修——Windows 金态（native 后端）无
  // 断言面，整族跳过（terminal-server-readonly-gate 同款门控）
  test.beforeAll(async ({ request }) => {
    test.skip(!serverIsLinux, 'tmux 域 spec 仅 Linux 服务端形态可跑（Windows 金态跳过）')
    const uh = await unlockHeaders(request)
    const info = await request.get(`${BASE}/api/terminals/tmux-info`, { headers: uh })
    const available = !!((await info.json()) as { data?: { available?: boolean } }).data?.available
    test.skip(!available, '服务端 tmux 不可用（未安装/版本过低），跳过')
  })

  test.beforeEach(async ({ request }) => {
    await cleanupShares(request)
  })

  let liveSessionId = ''
  test.afterEach(async ({ request }) => {
    if (liveSessionId) {
      const headers = await unlockHeaders(request)
      await request.delete(`${BASE}/api/terminals/${liveSessionId}`, { headers })
      liveSessionId = ''
    }
  })

  // 场景一（非备屏普通 shell + 30 行历史）：视口 24/24 真屏比对 + 历史行
  // scrollback 连续（上滚可达，不被可视屏重放覆写）+ SSE tail CRLF 形态
  test('非备屏：普通 shell 历史播种 → 视口逐行真屏比对 + scrollback 连续 + tail CRLF', async ({ page, request }) => {
    test.setTimeout(120_000)
    const headers = await unlockHeaders(request)
    const projectId = await getProjectId(request, headers)
    const shareBase = await getShareBase(request, headers)
    const markerBase = `SEEDNORM-${Date.now()}`
    const firstMarker = `${markerBase}-01`

    const sessionId = await createTerminal(request, headers, projectId, 'e2e-seed-norm')
    liveSessionId = sessionId
    const lines = Array.from({ length: 30 }, (_, i) => `echo ${markerBase}-${String(i + 1).padStart(2, '0')}`)
    await writeLines(request, headers, sessionId, lines)
    const tmuxSession = await findTmuxSession(projectId, firstMarker)
    const lastMarker = `${markerBase}-30`
    await expect
      .poll(() => runTmux(['capture-pane', '-t', tmuxSession, '-p']).then(r => r.out.includes(lastMarker)), { timeout: 15_000 })
      .toBeTruthy()

    const share = await request.post(`${BASE}/api/share/terminal`, { headers, data: { sessionId } })
    expect(share.ok()).toBeTruthy()
    const token = ((await share.json()) as ShareRow).token!

    // SSE 帧序 + 种子字节形态：hello 先于 tail；tail 为 CRLF 归一 + 真实光标 CUP、无 1049
    const { hello, tail } = await readHelloAndTail(shareBase, token)
    expect(JSON.parse(hello).rows).toBe(24)
    expect(tail).not.toContain('\x1b[?1049')
    expect(tail).toContain(firstMarker + '\r\n')
    expect(tail.match(/\x1b\[\d+;\d+H$/), 'seed must end with cursor CUP').toBeTruthy()

    // 访客页渲染：视口逐行 == capture-pane -p（24/24）
    await page.goto(`${shareBase}/s/${token}`)
    await expect(page.locator('.xterm-screen')).toBeVisible({ timeout: 20_000 })
    await expect(page.locator('#termBox')).toHaveAttribute('data-rows', '24', { timeout: 20_000 })
    await expectViewportMatchesRealScreen(page, tmuxSession)

    // 历史行上滚可达（历史模式兜底/原生 scrollback——不被可视屏重放覆写）
    const bb = await page.locator('#termBox').boundingBox()
    if (bb) {
      await page.mouse.move(bb.x + bb.width / 2, bb.y + bb.height / 2)
      for (let i = 0; i < 12; i++) await page.mouse.wheel(0, -240)
    }
    await expect
      .poll(async () => (await guestViewportRows(page)).some(r => r.includes(firstMarker)), { timeout: 10_000 })
      .toBeTruthy()
    // 回到底部后视口仍与真屏一致（follow 恢复）
    if (bb) {
      await page.mouse.move(bb.x + bb.width / 2, bb.y + bb.height / 2)
      for (let i = 0; i < 20; i++) await page.mouse.wheel(0, 480)
    }
    await expectEventuallyViewportMatches(page, tmuxSession)
  })

  // 场景二（备屏 TUI 逐秒绝对定位重绘）：TUI 内容钉在绝对行位（楼梯错位根修
  // 的直接证据）+ 视口 24/24 真屏比对 + SSE tail 1049 头 + TUI 退出后主屏恢复
  //（先历史后 1049——rmcup 使访客回到播种进主屏的历史）
  test('备屏：TUI 逐秒绝对定位重绘 → 视口逐行真屏比对 + tail 1049 头 + 退出恢复主屏', async ({ page, request }) => {
    test.setTimeout(150_000)
    const headers = await unlockHeaders(request)
    const projectId = await getProjectId(request, headers)
    const shareBase = await getShareBase(request, headers)
    const marker = `SEEDALT-${Date.now()}`

    const sessionId = await createTerminal(request, headers, projectId, 'e2e-seed-alt')
    liveSessionId = sessionId
    const lines = Array.from({ length: 30 }, (_, i) => `echo ${marker}-${String(i + 1).padStart(2, '0')}`)
    await writeLines(request, headers, sessionId, lines)
    const tmuxSession = await findTmuxSession(projectId, marker)

    // 备屏 TUI：固定内容逐秒绝对定位重绘（~35 轮，覆盖页面打开+比对全程），内容钉死行位
    const tui = "printf '\\033[?1049h'; for i in $(seq 1 35); do printf '\\033[H\\033[2J\\033[3;1HTUIE2E-ROW3\\033[8;1HTUIE2E-ROW8\\033[12;40HTUIE2E-ANCHOR'; sleep 1; done"
    await writeLines(request, headers, sessionId, [tui])
    await expect
      .poll(() => runTmux(['capture-pane', '-t', tmuxSession, '-p']).then(r => r.out.includes('TUIE2E-ROW8')), { timeout: 15_000 })
      .toBeTruthy()

    const share = await request.post(`${BASE}/api/share/terminal`, { headers, data: { sessionId } })
    expect(share.ok()).toBeTruthy()
    const token = ((await share.json()) as ShareRow).token!

    // SSE tail 形态：主屏历史在 1049 头之前（先历史后备屏）、可视屏在其后、光标 CUP 收尾
    const { tail } = await readHelloAndTail(shareBase, token)
    const altHead = '\x1b[?1049h\x1b[H\x1b[2J'
    const headIdx = tail.indexOf(altHead)
    expect(headIdx, 'alt header present in tail').toBeGreaterThan(0)
    expect(tail.slice(0, headIdx)).toContain(marker + '-01\r\n')
    expect(tail.slice(headIdx)).toContain('TUIE2E-ROW3')
    expect(tail.match(/\x1b\[\d+;\d+H$/), 'seed must end with cursor CUP').toBeTruthy()

    // 访客页渲染：TUI 内容钉在绝对行位（第 3/8 行——楼梯错位形态下必然漂移）、
    // 视口逐行 == capture-pane -p
    await page.goto(`${shareBase}/s/${token}`)
    await expect(page.locator('.xterm-screen')).toBeVisible({ timeout: 20_000 })
    await expect(page.locator('#termBox')).toHaveAttribute('data-rows', '24', { timeout: 20_000 })
    const rows = await guestViewportRows(page)
    expect(rows.length).toBe(24)
    expect(rows[2]).toContain('TUIE2E-ROW3')
    expect(rows[7]).toContain('TUIE2E-ROW8')
    await expectViewportMatchesRealScreen(page, tmuxSession)

    // TUI 退出（rmcup）：访客恢复主屏历史（播种历史不被备屏吞掉）
    await expect
      .poll(async () => (await guestViewportRows(page)).some(r => r.includes(marker) || r.includes('$') || r.includes('#')), { timeout: 45_000 })
      .toBeTruthy()
  })
})
