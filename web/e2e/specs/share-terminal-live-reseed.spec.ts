import { test, expect, type APIRequestContext, type Page } from '@playwright/test'
import { DEFAULT_PASSWORD } from '../../tests/helpers'
import { serverIsLinux } from '../../tests/dualpath'

/**
 * 终端直播访客订阅时重播种（P-20261216-2）E2E：
 * 存活馈线每次订阅现场重取整段历史（native 整段环形缓冲 / tmux 渲染态全史），
 * 访客不再只回创建时刻 512KB 原始尾流——晚加入访客与重连访客都能回看被尾流
 * 淘汰的历史。两拓扑同跑（Windows native / WSL tmux，dualpath.serverIsLinux
 * 只分 shell 语法）。
 * 读法：SSE 直读 tail（沿 share-terminal-live-replay.spec.ts 的
 * readHelloAndTail，拓扑中立——「真屏比对」族 tmux 专属且只读视口 DOM，
 * 访客页未暴露 xterm 实例）；灌入：生成命令单请求（行长 ~211B，case A 2800 行
 * ≈590KB：>512KB 尾流上限、>2000 行 wire 种子、ConPTY/tmux 折行放大约 1.4×
 * 后仍留在 native 环默认 1.6MB 与 tmux 20000 行 history-limit 之内）。
 * 用例 A「晚加入访客可见被尾流淘汰的历史」：标记行 → ~750KB 填充 → 建直播 →
 *   tail 含标记行（旧语义 tail 只有最后 512KB → 标记被淘汰 → 本断言淘汰旧实现）。
 * 用例 B「重连后历史不缩水」：标记行 → ~300KB → 建直播 → 读 tail（含标记）→
 *   再灌 ~500KB（标记后退 800KB > 512KB 尾流）→ 重读 tail 仍含标记行（新订阅
 *   =重连语义，重播种取回整段）。
 * 用例 C 页面冒烟：访客页正常渲染、无 console/pageerror（页面级验收面）。
 */

const BASE = process.env.PLAYWRIGHT_BASE_URL || 'http://localhost:9999'
const PROJECT_NAME = 'simple-coding'
const MARKER = 'RESEED-MARK-42'
// 行长 ~211B（tag+序号+200 pad）：case A 2800 行 ≈590KB > 512KB 尾流且 >2000
// 行 wire 种子；折行放大后仍留 1.6MB 环与 tmux history-limit 余量
const FILL_PAD = 'x'.repeat(200)
const FILL_A_LINES = 2800
const FILL_B1_LINES = 1200
const FILL_B2_LINES = 1600

interface TermShareRow {
  token: string
}

async function unlockHeaders(request: APIRequestContext): Promise<Record<string, string>> {
  const res = await request.post(`${BASE}/api/lock/unlock`, { data: { password: DEFAULT_PASSWORD } })
  const token = ((await res.json()) as { token?: string }).token || ''
  return { 'Content-Type': 'application/json', 'X-Lock-Token': token }
}

/** 清空全部分享（服务端全局状态，保证确定性） */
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

async function createTerminal(request: APIRequestContext, headers: Record<string, string>, projectId: string): Promise<string> {
  const res = await request.post(`${BASE}/api/terminals`, { headers, data: { projectId, name: 'e2e-reseed-src' } })
  expect(res.ok()).toBeTruthy()
  const id = ((await res.json()) as { data?: { id?: string } }).data?.id
  if (!id) throw new Error('terminal id missing')
  return id
}

/** 向会话写入一行命令并回车（生成命令单请求，远小于 broadcast 64KB 单请求上限） */
async function writeCommand(request: APIRequestContext, headers: Record<string, string>, sessionId: string, cmd: string): Promise<void> {
  const res = await request.post(`${BASE}/api/terminals/broadcast-write`, {
    headers, data: { ids: [sessionId], data: `${cmd}\r` },
  })
  expect(res.ok()).toBeTruthy()
}

/** 灌 FILL_LINES 行 ~250B 填充（~750KB）：shell 语法按拓扑分流，pad 字面量进命令文本 */
async function emitFiller(request: APIRequestContext, headers: Record<string, string>, sessionId: string, lines: number, tag: string): Promise<void> {
  const pad = 'x'.repeat(240)
  if (serverIsLinux) {
    await writeCommand(request, headers, sessionId, `for i in $(seq 1 ${lines}); do echo "${tag}-$i-${pad}"; done`)
  } else {
    // Windows native shell 候选序 pwsh→powershell→cmd→bash（terminal/shell_windows.go
    // shellCandidateNames）——实际必中 PowerShell，用 PS for 语句语法；cmd 的
    // for /l 在 PS 下 ParserError（P-20261216-2 实测：填充零输出、用例全红）
    await writeCommand(request, headers, sessionId, `for ($i = 1; $i -le ${lines}; $i++) { echo "${tag}-$i-${pad}" }`)
  }
}

/**
 * SSE 直读 hello+tail（协议面：tail 帧流式写出——本读法同时证明帧序与
 * 单事件形态：StdEncoding 无换行，整帧仍是一个 data 行）。解码走 binary
 * （latin1 保 ASCII 完整，标记断言不受多字节影响）。
 * 必须等 SSE 事件终止符 \n\n 到齐再解：tail 帧经 base64.NewEncoder 分片直写
 * （≈1MB 分多个 chunk 到达），见到事件头就切片会解出 base64 前缀（P-20261216-2
 * 实测：tail 恒 3~13KB 且逐次漂移）。StdEncoding 字母表无空白无换行，载荷行内
 * 不会出现 'data: '/'\n\n'，终止符判定无歧义
 */
async function readHelloAndTail(shareBase: string, token: string): Promise<{ hello: string; tail: string }> {
  const controller = new AbortController()
  const res = await fetch(`${shareBase}/s/${token}/stream`, { signal: controller.signal })
  if (!res.ok) throw new Error(`stream HTTP ${res.status}`)
  const reader = res.body!.getReader()
  const decoder = new TextDecoder()
  let buf = ''
  const deadline = Date.now() + 30_000
  try {
    while (Date.now() < deadline) {
      const tailIdx = buf.indexOf('event: tail')
      if (tailIdx >= 0) {
        const endIdx = buf.indexOf('\n\n', tailIdx)
        if (endIdx >= 0) {
          const dataIdx = buf.indexOf('data: ', tailIdx) + 'data: '.length
          const b64 = buf.slice(dataIdx, endIdx).trim()
          const helloIdx = buf.indexOf('event: hello')
          const helloData = buf.indexOf('data: ', helloIdx) + 'data: '.length
          const helloEnd = buf.indexOf('\n', helloData)
          return {
            hello: buf.slice(helloData, helloEnd).trim(),
            tail: Buffer.from(b64, 'base64').toString('binary'),
          }
        }
        // 整帧未到齐：继续读，不提前切片
      }
      const { value, done } = await reader.read()
      if (done) break
      buf += decoder.decode(value, { stream: true })
    }
    throw new Error('tail frame not seen within 30s')
  } finally {
    controller.abort()
  }
}

/** 轮询读 tail 直到断言通过或超时（生成命令输出经 PTY 落环有秒级时延） */
async function readTailUntil(
  shareBase: string,
  token: string,
  until: (tail: string) => boolean,
  timeoutMs = 60_000,
): Promise<string> {
  const deadline = Date.now() + timeoutMs
  let last = ''
  while (Date.now() < deadline) {
    try {
      last = (await readHelloAndTail(shareBase, token)).tail
      if (until(last)) return last
    } catch (e) {
      last = String(e)
    }
    await new Promise(r => setTimeout(r, 1500))
  }
  throw new Error(`tail predicate not met within ${timeoutMs}ms; last tail len=${last.length} head=${last.slice(0, 120)}`)
}

test.describe('share-terminal-live-reseed', () => {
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

  test('用例 A：晚加入访客可见被尾流淘汰的历史标记行（订阅时重播种）', async ({ request }) => {
    test.setTimeout(240_000)
    const headers = await unlockHeaders(request)
    const projectId = await getProjectId(request, headers)
    const shareBase = await getShareBase(request, headers)
    const sessionId = await createTerminal(request, headers, projectId)
    liveSessionId = sessionId

    // 标记行先落历史，再灌 ~590KB 填充（>512KB 尾流、>2000 行 wire 种子）
    await writeCommand(request, headers, sessionId, `echo ${MARKER}`)
    await emitFiller(request, headers, sessionId, FILL_A_LINES, 'fillA')

    // 建直播后订阅：tail 必须含被 512KB 尾流淘汰的标记行与最新内容
    const share = await request.post(`${BASE}/api/share/terminal`, { headers, data: { sessionId } })
    expect(share.ok()).toBeTruthy()
    const token = ((await share.json()) as { data?: TermShareRow }).data!.token!

    const tail = await readTailUntil(shareBase, token, t => t.includes(MARKER) && t.includes(`fillA-${FILL_A_LINES}-`))
    expect(tail).toContain(MARKER)
    expect(tail).toContain(`fillA-${FILL_A_LINES}-`)
  })

  test('用例 B：先来的访客重连后历史不缩水（标记行后退 800KB 仍可回看）', async ({ request }) => {
    test.setTimeout(240_000)
    const headers = await unlockHeaders(request)
    const projectId = await getProjectId(request, headers)
    const shareBase = await getShareBase(request, headers)
    const sessionId = await createTerminal(request, headers, projectId)
    liveSessionId = sessionId

    await writeCommand(request, headers, sessionId, `echo ${MARKER}`)
    // ~250KB（1200 行）：标记行尚在 512KB 尾流窗口内
    await emitFiller(request, headers, sessionId, FILL_B1_LINES, 'fillB1')

    const share = await request.post(`${BASE}/api/share/terminal`, { headers, data: { sessionId } })
    expect(share.ok()).toBeTruthy()
    const token = ((await share.json()) as { data?: TermShareRow }).data!.token!

    // 首连（订阅 #1）：标记行可见
    const tail1 = await readTailUntil(shareBase, token, t => t.includes(MARKER))
    expect(tail1).toContain(MARKER)

    // 再灌 ~340KB（1600 行）：标记行后退 ~590KB（>512KB）——旧语义尾流
    // （最后 512KB）必然淘汰标记；新订阅（=重连语义，重播种取整段）仍可回看
    await emitFiller(request, headers, sessionId, FILL_B2_LINES, 'fillB2')
    const tail2 = await readTailUntil(shareBase, token, t => t.includes(MARKER) && t.includes(`fillB2-${FILL_B2_LINES}-`))
    expect(tail2).toContain(MARKER)
    expect(tail2).toContain(`fillB2-${FILL_B2_LINES}-`)
  })

  test('用例 C：访客页正常渲染重播种后的深历史（无 console/pageerror）', async ({ page, request }) => {
    test.setTimeout(240_000)
    const consoleErrors: string[] = []
    const pageErrors: string[] = []
    page.on('console', m => {
      if (m.type() === 'error') consoleErrors.push(m.text())
    })
    page.on('pageerror', e => pageErrors.push(String(e)))

    const headers = await unlockHeaders(request)
    const projectId = await getProjectId(request, headers)
    const shareBase = await getShareBase(request, headers)
    const sessionId = await createTerminal(request, headers, projectId)
    liveSessionId = sessionId

    await writeCommand(request, headers, sessionId, `echo ${MARKER}`)
    await emitFiller(request, headers, sessionId, 1200, 'fillC')

    const share = await request.post(`${BASE}/api/share/terminal`, { headers, data: { sessionId } })
    expect(share.ok()).toBeTruthy()
    const token = ((await share.json()) as { data?: TermShareRow }).data!.token!

    // 访客页打开：xterm 渲染 + 深历史 tail 解析落屏不炸页面
    await page.goto(`${shareBase}/s/${token}`)
    await expect(page.locator('.xterm-screen')).toBeVisible({ timeout: 30_000 })
    // 最新输出已铺开（fillC 行进视口——xterm-rows 只渲染视口行，取末段行）
    await expect(page.locator('.xterm-rows')).toContainText('fillC-', { timeout: 45_000 })
    expect(pageErrors).toEqual([])
  })
})
