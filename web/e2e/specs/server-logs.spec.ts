import { test, expect, type Page } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { DEFAULT_PASSWORD, fixedLocale, gotoAndUnlock, projectCardByName } from '../../tests/helpers'
import { API_BASE } from '../../tests/api-base'

/**
 * 服务日志查看器 E2E（P-20261008-15）：本机服务自身运行日志的应用内只读面
 * （GET /api/system/logs 尾部窗口 + GET /api/system/logs/dates 日期清单，
 * 设置·系统监控分区「服务日志」承载）。
 *
 *   1. API 形状（真实例）：dates 降序日期数组；tail 响应五字段齐备、masked
 *      默认开、limit 截尾；q 过滤命中行全部包含关键词；非法日期 400。
 *      服务端倒读/遮蔽/预算语义由 Go 单测覆盖
 *      （server/api/system/servicelogs_test.go），此处只对账契约面。
 *   2. UI 链路（网络层 mock，确定性夹具）：窗口渲染 + 截尾/遮蔽注记 + 关键词
 *      过滤（防抖后带 q 重拉）+ 日期切换（带 date 重拉）+ 复制到剪贴板含尾部
 *      + 「交给智能体修复」POST /api/terminals launchArgs 含日志尾部
 *      （error-to-agent 同款请求体断言）。
 */

const MARKER = 'SVCLOG-E2E-MARKER'

// ── UI 夹具：窗口 5 行（首行早、尾行新，截尾语义）───────────────────────
const TAIL_LINES = [
  '2026-10-24 09:00:01 [INFO] simple-coding starting',
  '2026-10-24 09:00:02 [INFO] kernel modules started',
  `2026-10-24 09:00:03 [WARN] watcher degraded ${MARKER}-WARN-1`,
  '2026-10-24 09:00:04 [INFO] gin GET /api/health 200',
  `2026-10-24 09:00:05 [ERROR] update check failed ${MARKER}-BOOT-COMPLETE`,
]

function tailBody(date: string, lines: string[]) {
  return {
    data: { date, lines, truncated: true, missing: false, masked: true },
  }
}

/**
 * 导出状态端点 mock（P-20261223-2 S4）：前端导出流程先查状态排队（running/
 * 冷却等待），触发直链后轮询 lastRun 判本次结局——判据是「lastRun.startedAt
 * 相对触发前快照变化」（无时钟假设）。夹具让每次查询返回自增 startedAt 的
 * 已完结态：排队判定恒立即放行（闸空闲），结局轮询一跳即中（触发后的查询
 * startedAt 必然不同）。必须在 export* 通配路由**之后**注册——Playwright
 * 后注册者先命中，否则 /export/status 会被 export* 夹具误接成体量预览。
 */
function mockExportStatus(page: Page): { calls: number } {
  const state = { calls: 0 }
  void page.route('**/api/system/diagnostics/export/status', (route) => {
    state.calls++
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          running: false,
          elapsedMs: 0,
          cooldownRemainingMs: 0,
          lastRun: {
            startedAt: new Date(Date.UTC(2026, 11, 24, 9, 0, state.calls)).toISOString(),
            durationMs: 9000,
            bytes: 2048,
            entries: 9,
          },
        },
      }),
    })
  })
  return state
}

/** 打开设置·系统监控分区（monitor-trend 同入口），等待服务日志分区挂载 */
async function openServerLogs(page: Page) {
  await fixedLocale(page)
  await gotoAndUnlock(page, `${API_BASE}/`)
  await projectCardByName(page, 'simple-coding').first().click()
  await page.waitForURL('**/project')
  await page.locator('.rail-btn[title="设置"]').click()
  await expect(page.locator('.n-modal.settings-modal')).toBeVisible({ timeout: 3000 })
  // 分区语义锚点（P-20261002-151）：不依赖导航序下标
  await page.locator('[data-testid="settings-nav-monitor"]').click()
  const section = page.locator('[data-testid="svclog"]')
  await expect(section).toBeVisible({ timeout: 5000 })
  return section
}

test.describe('服务日志 API 形状（真实例）', () => {
  test('dates 清单：降序日期数组；tail 窗口：五字段齐备 + masked 默认开 + q 过滤', async ({ request }) => {
    const datesRes = await request.get(`${API_BASE}/api/system/logs/dates`)
    expect(datesRes.status()).toBe(200)
    const dates = ((await datesRes.json()) as { data?: string[] }).data || []
    // 实例运行中当日日志文件必在（gin 访问日志每请求落盘）；降序 = 字典序降序
    expect(dates.length).toBeGreaterThan(0)
    for (const d of dates) expect(d).toMatch(/^\d{4}-\d{2}-\d{2}$/)
    expect([...dates].sort().reverse()).toEqual(dates)

    // 尾部窗口：五字段齐备；limit 生效；masked 默认开（服务端遮蔽防线在册）
    const tailRes = await request.get(`${API_BASE}/api/system/logs?limit=5`)
    expect(tailRes.status()).toBe(200)
    const tail = ((await tailRes.json()) as { data?: { date: string; lines: string[]; truncated: boolean; missing: boolean; masked: boolean } }).data
    expect(tail).toBeTruthy()
    expect(tail!.date).toMatch(/^\d{4}-\d{2}-\d{2}$/)
    expect(Array.isArray(tail!.lines)).toBe(true)
    expect(tail!.lines.length).toBeLessThanOrEqual(5)
    expect(tail!.missing).toBe(false)
    expect(tail!.masked).toBe(true)
    expect(typeof tail!.truncated).toBe('boolean')

    // q 过滤：实例自身访问日志恒含 gin 请求行——命中行全部包含关键词
    //（大小写不敏感）；本请求自身也会产生日志行，不受窗口截取时点影响
    const qRes = await request.get(`${API_BASE}/api/system/logs?q=gin&limit=50`)
    expect(qRes.status()).toBe(200)
    const qTail = ((await qRes.json()) as { data?: { lines: string[]; missing: boolean } }).data
    expect(qTail!.missing).toBe(false)
    for (const line of qTail!.lines) {
      expect(line.toLowerCase()).toContain('gin')
    }

    // 非法日期：400（稳定原文，agent/前端可编程分支）
    const bad = await request.get(`${API_BASE}/api/system/logs?date=not-a-date`)
    expect(bad.status()).toBe(400)
  })
})

test.describe('服务日志 UI 链路（mock 夹具）', () => {
  test('窗口渲染 + 截尾/遮蔽注记 + 过滤重拉 + 日期切换 + 复制剪贴板含尾部', async ({ page }) => {
    test.setTimeout(120_000)
    // 请求对账：过滤/切日期的重拉参数
    const tailUrls: string[] = []
    await page.route('**/api/system/logs/dates', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: ['2026-10-23', '2026-10-22'] }) }))
    // `*` 不跨 `/`：匹配 /api/system/logs（首拉无 query）与 ?limit=... 形态，
    // 不误伤 /api/system/logs/dates
    await page.route('**/api/system/logs*', (route) => {
      const url = new URL(route.request().url())
      tailUrls.push(url.search)
      const q = url.searchParams.get('q') || ''
      const date = url.searchParams.get('date') || '2026-10-24'
      // 夹具对账：q=MARKER 只回 2 条命中（WARN 行与 ERROR 行）；否则全窗
      const lines = q.includes(MARKER)
        ? TAIL_LINES.filter((l) => l.includes(MARKER))
        : TAIL_LINES
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(tailBody(date, lines)) })
    })
    // 首拉之外其余 API 放行真实例（gotoAndUnlock 链路依赖）

    const section = await openServerLogs(page)

    // 窗口渲染：尾部最新行在场；截尾 + 遮蔽注记齐备；行数计数
    const lines = section.locator('[data-testid="svclog-lines"]')
    await expect(lines).toContainText(`${MARKER}-BOOT-COMPLETE`)
    await expect(lines).toContainText('simple-coding starting')
    await expect(section.locator('[data-testid="svclog-truncated"]')).toBeVisible()
    await expect(section.locator('[data-testid="svclog-masked"]')).toBeVisible()
    await expect(section.locator('[data-testid="svclog-meta"]')).toContainText('5 行')

    // 关键词过滤：防抖后带 q 重拉，窗口只剩命中行、计数同步
    await section.locator('[data-testid="svclog-search"] input').fill(MARKER)
    const filtered = section.locator('[data-testid="svclog-lines"]')
    await expect.poll(() => tailUrls.some((s) => s.includes('q='))).toBe(true)
    await expect(filtered).toContainText(`${MARKER}-WARN-1`)
    await expect(filtered).toContainText(`${MARKER}-BOOT-COMPLETE`)
    await expect(filtered).not.toContainText('simple-coding starting')
    await expect(section.locator('[data-testid="svclog-meta"]')).toContainText('2 行')

    // 复制到剪贴板：含日志尾部（错误日志面板 copyRaw 同族交互）
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
    await section.locator('[data-testid="svclog-copy"]').click()
    const clip = await page.evaluate(() => navigator.clipboard.readText())
    expect(clip.replace(/\r\n/g, '\n')).toContain(`${MARKER}-BOOT-COMPLETE`)

    // 日期切换：带 date 参数重拉（NSelect 语义锚点内点选历史日期档）
    await section.locator('[data-testid="svclog-date"]').click()
    await page.locator('.n-base-select-option').filter({ hasText: '2026-10-23' }).click()
    await expect.poll(() => tailUrls.some((s) => s.includes('date=2026-10-23'))).toBe(true)

    // 刷新按钮在场可用（手动重拉入口）
    await expect(section.locator('[data-testid="svclog-refresh"]')).toBeEnabled()
  })

  test('「交给智能体修复」→ POST /api/terminals launchArgs 含日志尾部（error-to-agent 同族）', async ({ page, request }) => {
    test.setTimeout(120_000)
    await page.route('**/api/system/logs/dates', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: [] }) }))
    await page.route('**/api/system/logs*', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(tailBody('2026-10-24', TAIL_LINES)) }))

    // 会话表清场（error-to-agent 同款：恰一条断言基于空白会话表）
    const unlock = await request.post(`${API_BASE}/api/lock/unlock`, { data: { password: DEFAULT_PASSWORD } })
    const headers = { 'Content-Type': 'application/json', 'X-Lock-Token': ((await unlock.json()) as { token?: string }).token || '' }
    const listRes = await request.get(`${API_BASE}/api/terminals`, { headers })
    for (const s of ((await listRes.json()) as { data?: { id: string }[] }).data || []) {
      await request.delete(`${API_BASE}/api/terminals/${s.id}`, { headers })
    }

    await openServerLogs(page)
    // 无项目上下文也可发起（serverLog 免项目链）：设置面从项目页打开，此处
    // 项目在场 → dir=项目根；断言走请求体，与 dir 形态解耦
    const reqPromise = page.waitForRequest((r) => r.url().includes('/api/terminals') && r.method() === 'POST')
    await page.locator('[data-testid="svclog-agent"]').click()

    const req = await reqPromise
    const body = req.postDataJSON() as { kind?: string; launchArgs?: string }
    expect(body.kind).toBe('agent')
    // prompt：服务日志头行 + 日期对账锚 + 尾部窗口（含最新行）
    expect(body.launchArgs).toContain('服务运行日志')
    expect(body.launchArgs).toContain('2026-10-24')
    expect(body.launchArgs).toContain(`${MARKER}-BOOT-COMPLETE`)

    // 收尾：清掉本用例创建的会话，不污染共享实例
    const after = await request.get(`${API_BASE}/api/terminals`, { headers })
    for (const s of ((await after.json()) as { data?: { id: string }[] }).data || []) {
      await request.delete(`${API_BASE}/api/terminals/${s.id}`, { headers })
    }
  })
})

/**
 * 诊断包导出 E2E（P-20261122-10 S2a / P-20261127-1 修订）：设置·系统监控
 * 「服务日志」分区的「导出诊断包」按钮 + GET /api/system/diagnostics/export。
 *
 *   1. API 形状（真实例）：probe=1 只回体量预览（200 JSON，files/totals/limits
 *      齐备、凭据路径不入清单、缺席条目可见）；不触发打包 → 不吃 30s 冷却、
 *      可安全重复跑。正式导出的 zip 内容/脱敏/预算语义由 Go 单测覆盖
 *      （server/diagnostics + server/api/system/diagnostics_test.go）。
 *   2. UI 链路（网络层 mock，确定性夹具）：点按钮 → 先带 probe=1 取体量 →
 *      恒先自动 POST 一份最新浏览器快照（P-20261127-1：点一次 B 拿全两面
 *      证据；不再读「点过 A 没有」的前端 5min 窗口）→ 先查导出状态排队
 *      （P-20261223-2：running/冷却等待，闸空闲即放行）→ 触发同源直链下载
 *      （不经 blob）→ 轮询 lastRun 如实提示成败（「已生成」带字节/用时）→
 *      体量提示就地可见。
 */
const PROBE_FIXTURE = {
  generatedAt: '2026-10-24T09:00:00Z',
  version: '0.0.1-test',
  source: 'api',
  mask: true,
  logDays: 3,
  files: [
    { name: 'logs/codecombo-2026-10-24.log', status: 'present', originalBytes: 1048576, includedBytes: 1048576 },
    { name: 'logs/update.log', status: 'absent', originalBytes: 0, includedBytes: 0, reason: 'expected file absent' },
    { name: 'logs/dsh-web.log', status: 'present', originalBytes: 524288, includedBytes: 524288 },
  ],
  totals: { files: 3, packedFiles: 3, absent: 1, truncated: 0, omitted: 0, includedBytes: 1572864, zipUpperBoundBytes: 1572864 },
  limits: { fullFileBytes: 8388608, headBytes: 2097152, tailBytes: 14680064, rawBudgetBytes: 100663296, zipCapBytes: 67108864 },
  derivedFiles: ['README.txt', 'manifest.json', 'logs-summary.txt'],
}

test.describe('诊断包导出 API 形状（真实例）', () => {
  test('probe=1 体量预览：files/totals/limits 齐备 + 凭据路径不在清单', async ({ request }) => {
    const res = await request.get(`${API_BASE}/api/system/diagnostics/export?probe=1`)
    expect(res.status()).toBe(200)
    const data = ((await res.json()) as {
      data?: {
        files?: { name: string; status: string; includedBytes: number }[]
        totals?: { files: number; packedFiles: number; includedBytes: number }
        limits?: { rawBudgetBytes: number; zipCapBytes: number }
        derivedFiles?: string[]
      }
    }).data
    expect(data).toBeTruthy()
    expect(data!.files!.length).toBeGreaterThan(0)
    // 实例运行中当天主日志必在（packedFiles>0 即证明计划里真有东西要打）
    expect(data!.totals!.packedFiles).toBeGreaterThan(0)
    expect(data!.limits!.rawBudgetBytes).toBe(96 * 1024 * 1024)
    expect(data!.limits!.zipCapBytes).toBe(64 * 1024 * 1024)
    expect(data!.derivedFiles!.length).toBeGreaterThan(0)
    // dsh-web.log 在 DataDir 根不在 logs/——显式列举才会出现在清单里
    expect(data!.files!.some((f) => f.name === 'logs/dsh-web.log')).toBe(true)
    // 更新链条目恒在清单（缺席则 status=absent，本身就是判别证据）
    expect(data!.files!.some((f) => f.name.startsWith('logs/update'))).toBe(true)
    // 凭据路径绝不出现
    for (const f of data!.files!) {
      expect(f.name).not.toContain('master-key')
      expect(f.name).not.toContain('config.json')
    }
  })
})

test.describe('诊断包导出 UI 链路（mock 夹具）', () => {
  test('点「导出诊断包」→ 先 probe 取体量 + 同批双 POST（快照+终端事件）→ 直链携带 clientReport=1&terminalEvents=1 + 体量提示可见', async ({ page }) => {
    test.setTimeout(120_000)
    const probeCalls: string[] = []
    const postBodies: Array<Record<string, unknown>> = []
    const termBodies: Array<Record<string, unknown>> = []
    // 下载导航在 Chromium 里由浏览器网络栈发起，page.route 不保证拦得到
    // （实测：直链请求直接打到真实例，suggestedFilename 带服务端时间戳）——
    // 这里改在 DOM 层截获程序化锚点点击：断言「先 probe/POST、再发起同源直链」的
    // 契约，且**不重复打真包**（真包产出/流式/脱敏由 Go 单测 + 本文件真实例
    // probe 用例覆盖，避免 e2e 每次跑都做一次几十 MB 的采集）
    await page.addInitScript(() => {
      const w = window as unknown as { __diagClicks?: { href: string; download: string }[] }
      w.__diagClicks = []
      const origClick = HTMLAnchorElement.prototype.click
      HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
        if (this.href.includes('/api/system/diagnostics/export')) {
          w.__diagClicks!.push({ href: this.href, download: this.download })
          return // 拦下真实导航（测的是触发契约，不是再打一次包）
        }
        return origClick.call(this)
      }
    })
    await page.route('**/api/system/logs/dates', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: [] }) }))
    await page.route('**/api/system/logs*', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(tailBody('2026-10-24', TAIL_LINES)) }))
    await page.route('**/api/system/diagnostics/export*', (route) => {
      const url = new URL(route.request().url())
      probeCalls.push(url.search)
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: PROBE_FIXTURE }) })
    })
    // 导出状态面（P-20261223-2）：先查状态排队 → 直链 → 轮询 lastRun 结局；
    // 在 export* 之后注册防 /export/status 被上面的通配误接
    const status = mockExportStatus(page)
    // 浏览器快照上传（P-20261127-1）：点 B 恒先自动 POST，成功才带 clientReport=1
    await page.route('**/api/system/diagnostics/client-report', (route) => {
      postBodies.push(route.request().postDataJSON() as Record<string, unknown>)
      return route.fulfill({ status: 200, contentType: 'application/json', body: '{"ok":true}' })
    })
    // 终端事件取证腿（P-20261207-3）：同批双 POST 的第二腿（串行于快照腿之后，
    // 复用其会话 cookie），成功才带 terminalEvents=1
    await page.route('**/api/system/diagnostics/terminal-events', (route) => {
      termBodies.push(route.request().postDataJSON() as Record<string, unknown>)
      return route.fulfill({ status: 200, contentType: 'application/json', body: '{"ok":true}' })
    })

    const section = await openServerLogs(page)
    await section.locator('[data-testid="svclog-diag"]').click()

    // 先 probe（体量预览），再同批双 POST，最后触发下载直链
    await expect.poll(() => probeCalls.length).toBeGreaterThan(0)
    expect(probeCalls[0]).toContain('probe=1')
    // 锚点点击发生在 probe+POST 都回来之后（axios 解包 → triggerDirectDownload）：
    // 请求被拦获的瞬间页面侧还没点，必须轮询等点击落账
    await expect.poll(async () => page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string; download: string }[] }).__diagClicks.length),
    { timeout: 10_000 }).toBe(1)
    const clicks = await page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string; download: string }[] }).__diagClicks)
    // 直链形态：同源导出端点 + days 参数，不带 probe（probe 只用于预览）；
    // P-20261127-1：点 B 恒先自动 POST 浏览器快照（handler await POST 成功后才
    // 触发直链），直链携带 clientReport=1——服务端按会话窗把快照作
    // state/browser.json 派生条目入包（zip 面语义由 Go 单测守，此处不真实下载）；
    // P-20261207-3：终端事件腿同理携带 terminalEvents=1
    expect(clicks[0].href).toContain('/api/system/diagnostics/export')
    expect(clicks[0].href).toContain('days=3')
    expect(clicks[0].href).not.toContain('probe')
    expect(clicks[0].href).toContain('clientReport=1')
    expect(clicks[0].href).toContain('terminalEvents=1')
    // 先 POST 后直链的时序由 handler 结构保证（await POST → click），POST 已落账；
    // 双腿串行：终端事件腿在快照腿之后（复用其种下的会话 cookie，服务端同 sid）
    expect(postBodies.length).toBe(1)
    expect(termBodies.length).toBe(1)
    // POST 体是 server 作用域裁剪版（与按钮 A 同一上传通道/形状）
    expect(postBodies[0]).not.toHaveProperty('resource')
    // 终端事件腿体形状：schemaVersion=1 + events ≤50（环 80 条全量只走本地 Blob）
    expect(termBodies[0]).toHaveProperty('schemaVersion', 1)
    expect(Array.isArray(termBodies[0]!.events)).toBe(true)
    expect((termBodies[0]!.events as unknown[]).length).toBeLessThanOrEqual(50)
    // 锚点 download 兜底名（服务端 Content-Disposition 是保存名权威，这里只
    // 守兜底名不变，别让重构把它改成 undefined）
    expect(clicks[0].download).toBe('codecombo-diagnostics.zip')
    // 体量提示就地可见（文件数来自 probe 响应）
    await expect(section.locator('[data-testid="svclog-diag-size"]')).toContainText('3 个文件')

    // 状态面契约（P-20261223-2 S4）：一次导出点击 = 状态查询×2（排队判定 +
    // 触发后结局轮询一跳即中）；成功提示按 lastRun 结局如实出现（「已生成」
    // 不承诺「已保存」——浏览器侧落盘成败只看下载栏）
    await expect.poll(() => status.calls, { timeout: 10_000 }).toBe(2)
    await expect(page.locator('.n-message').filter({ hasText: '诊断包已生成' })).toBeVisible({ timeout: 10_000 })

    // 深度诊断复选框（P-20261124-1）：勾选后 probe 与直链都带 deep——
    // 前端只做参数透传，30s 预算/深探针语义由 Go 单测覆盖。
    // 形态差异是既有传输层决定的：probe 走 axios 的 params（布尔序列化成
    // deep=true），直链走 URLSearchParams（按 API 契约 deep=1）；服务端
    // diagDeepEnabled 两种都认，所以断言按语义匹配而不是钉字面量。
    const deepBox = section.locator('[data-testid="svclog-diag-deep"]')
    await expect(deepBox).toBeVisible()
    await deepBox.click()
    await section.locator('[data-testid="svclog-diag"]').click()
    await expect.poll(() => probeCalls.length, { timeout: 10_000 }).toBe(2)
    expect(probeCalls[1]).toMatch(/[?&]deep=(1|true)(&|$)/)
    // 第二次点击恒再发一份新快照（环实时变、最新最有价值；服务端 ≤4 份滚动兜底）
    await expect.poll(() => postBodies.length, { timeout: 10_000 }).toBe(2)
    // 终端事件腿同样每击必发（同批第二腿）
    await expect.poll(() => termBodies.length, { timeout: 10_000 }).toBe(2)
    await expect.poll(async () => page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string; download: string }[] }).__diagClicks.length),
    { timeout: 10_000 }).toBe(2)
    const deepClicks = await page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string; download: string }[] }).__diagClicks)
    expect(deepClicks[1].href).toContain('deep=1')
    expect(deepClicks[1].href).toContain('clientReport=1')
    expect(deepClicks[1].href).toContain('terminalEvents=1')
    // 第二次点击同样状态查询×2（排队判定 + 结局轮询）
    await expect.poll(() => status.calls, { timeout: 10_000 }).toBe(4)
  })
})

/**
 * 浏览器诊断导出 E2E（P-20261124-2 S1a⑤ + P-20261126-2 P-2b / P-20261127-1 修订）：
 * 同一分区的「导出浏览器诊断」按钮（按钮 A）= 本地 Blob 下载保底（不经服务器，
 * 服务器卡死时仍可用）+ 下载成功后异步附带 POST /api/system/diagnostics/client-report
 * （server 作用域裁剪版：entries ≤50 / 无 resource / 无 UA / 无 protocol）。
 * 「导出诊断包」（按钮 B）不再读「点过 A 没有」的前端 5min 窗口——点 B 恒先
 * 自动 POST 一份新快照，成功才带 clientReport=1；失败/超时直链退化纯服务端包
 * 不阻断。脱敏/白名单/环上限由 vitest 覆盖（web/src/utils/browserDiagnostics.test.ts），
 * 此处守集成契约：下载文件名形态、JSON 顶层 schema、POST 体形状、携带参数。
 */
test.describe('自动快照状态行与附带参数（P-20261127-6）', () => {
  test('API：auto-snapshots 清单形状齐备（enabled/intervalMin/count/corrupt/items/latest/latestReason）', async ({ request }) => {
    const res = await request.get(`${API_BASE}/api/system/diagnostics/auto-snapshots`)
    expect(res.status()).toBe(200)
    const data = ((await res.json()) as {
      data?: {
        dir: string
        enabled: boolean
        intervalMin: number
        count: number
        totalBytes: number
        corrupt: number
        items: { file: string; generatedAt: string; trigger: string; bytes: number }[]
        latest?: { file: string }
        latestReason?: string
      }
    }).data
    expect(data).toBeTruthy()
    expect(data!.dir).toBe('$DATA_DIR/diagnostics/auto')
    expect(data!.enabled).toBe(true) // worktree 实例起服务即拉起快照器
    expect(data!.intervalMin).toBeGreaterThan(0) // 缺省开（360=6h）
    expect(Array.isArray(data!.items)).toBe(true)
    if (data!.count === 0) {
      // 缺席即证据：无存档时必须给出缘由
      expect(data!.latestReason).toBeTruthy()
    } else {
      expect(data!.latest!.file).toBe(data!.items[0]!.file)
    }
  })

  test('UI：状态行渲染「尚无存档/最近时刻」读数；损坏计数 chip 仅在 corrupt>0 时出现', async ({ page }) => {
    await openServerLogs(page)
    const section = page.locator('[data-testid="svclog"]')
    const state = section.locator('[data-testid="svclog-autosnap-state"]')
    await expect(state).toBeVisible({ timeout: 5000 })
    const text = await state.textContent()
    // 真实例：快照器默认开——读数必为「尚无存档」或「最近 …」两种形态之一
    expect(text).toMatch(/自动快照：/)
    // corrupt=0 时损坏 chip 不渲染
    await expect(section.locator('[data-testid="svclog-autosnap-corrupt"]')).toHaveCount(0)
  })

  test('导出直链缺省不带 autoSnapshot 参数（附带缺省开）——关是用户显式意图，UI 恒不带参数', async ({ page }) => {
    test.setTimeout(120_000)
    await page.addInitScript(() => {
      const w = window as unknown as { __diagClicks: { href: string }[] }
      w.__diagClicks = []
      const orig = HTMLAnchorElement.prototype.click
      HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
        if (this.download) {
          const w = window as unknown as { __diagClicks: { href: string }[] }
          w.__diagClicks.push({ href: this.href })
          return
        }
        return orig.call(this)
      }
    })
    // 导出状态面 mock（P-20261223-2 S4）：排队判定/结局轮询不再打真实例，
    // 直链触发在状态判定放行后立即落账
    mockExportStatus(page)
    const section = await openServerLogs(page)
    await section.locator('[data-testid="svclog-diag"]').click()
    await expect.poll(async () => page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string }[] }).__diagClicks.length),
    { timeout: 15_000 }).toBeGreaterThan(0)
    const clicks = await page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string }[] }).__diagClicks)
    // 附带缺省开：前端不显式带 autoSnapshot=0（关是用户显式意图，UI 无开关入口）
    for (const c of clicks) {
      expect(c.href).not.toContain('autoSnapshot=0')
    }
  })
})

test.describe('浏览器诊断导出 UI（真实例页面 + 本地 Blob 下载 + 附带上传）', () => {
  test('点「导出浏览器诊断」→ 本地 JSON 下载 + 异步 POST；点「导出诊断包」恒再发新快照 → 直链携带 clientReport=1', async ({ page }) => {
    test.setTimeout(120_000)
    const postBodies: Array<Record<string, unknown>> = []
    await page.route('**/api/system/diagnostics/client-report', (route) => {
      postBodies.push(route.request().postDataJSON() as Record<string, unknown>)
      return route.fulfill({ status: 200, contentType: 'application/json', body: '{"ok":true}' })
    })
    // 终端事件腿（P-20261207-3）同样拦下（mock 响应无 Set-Cookie，服务端会话窗
    // 不被测试流量占位；断言见「导出诊断包」点击后的直链参数）
    let termPosted = 0
    await page.route('**/api/system/diagnostics/terminal-events', (route) => {
      termPosted++
      return route.fulfill({ status: 200, contentType: 'application/json', body: '{"ok":true}' })
    })
    await page.route('**/api/system/logs/dates', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: [] }) }))
    await page.route('**/api/system/logs*', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(tailBody('2026-10-24', TAIL_LINES)) }))
    await page.route('**/api/system/diagnostics/export*', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: PROBE_FIXTURE }) }))
    // 导出状态面（P-20261223-2 S4）：先查状态排队 → 直链 → 轮询 lastRun 结局；
    // 在 export* 之后注册防 /export/status 被上面的通配误接
    mockExportStatus(page)
    // 直链在 DOM 层截获（不真实下载几十 MB 的包，与上方导出测试同一契约锚）
    await page.addInitScript(() => {
      const w = window as unknown as { __diagClicks?: { href: string; download: string }[] }
      w.__diagClicks = []
      const origClick = HTMLAnchorElement.prototype.click
      HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
        if (this.href.includes('/api/system/diagnostics/export')) {
          w.__diagClicks!.push({ href: this.href, download: this.download })
          return
        }
        return origClick.call(this)
      }
    })

    const section = await openServerLogs(page)
    const btn = section.locator('[data-testid="svclog-browser-diag"]')
    await expect(btn).toBeVisible()
    await expect(btn).toContainText('导出浏览器诊断')

    const [download] = await Promise.all([
      page.waitForEvent('download'),
      btn.click(),
    ])
    // 文件名只用 [0-9A-Za-z.-]（跨平台安全，不带冒号）
    expect(download.suggestedFilename()).toMatch(/^browser-diagnostics-[0-9A-Za-z.-]+\.json$/)
    const raw = readFileSync(await download.path(), 'utf8')
    const payload = JSON.parse(raw) as {
      schemaVersion?: number
      page?: { protocol?: string; timezone?: string; tzOffsetMinutes?: number; visibility?: string; userAgent?: string }
      entries?: unknown[]
      ws?: unknown[]
      terminalEvents?: Array<{ kind?: string; sessionId?: string; detail?: string }>
      resource?: unknown[]
      truncated?: boolean
    }
    expect(payload.schemaVersion).toBe(1)
    expect(['http:', 'https:']).toContain(payload.page?.protocol)
    expect(typeof payload.page?.timezone).toBe('string')
    expect(typeof payload.page?.tzOffsetMinutes).toBe('number')
    expect(payload.page?.userAgent?.length ?? 0).toBeLessThanOrEqual(256)
    expect(Array.isArray(payload.entries)).toBe(true)
    expect(Array.isArray(payload.ws)).toBe(true)
    expect(Array.isArray(payload.resource)).toBe(true)
    // 终端事件节（P-20261207-2 S2）：本地 Blob 导出必须携带 pane 级终端事件环；
    // 会话 id 模板化（长 hex 段不出原文）、无终端内容字节
    expect(Array.isArray(payload.terminalEvents)).toBe(true)
    for (const te of payload.terminalEvents ?? []) {
      expect(typeof te.kind).toBe('string')
      expect(typeof te.sessionId).toBe('string')
      expect(te.sessionId!.length).toBeLessThanOrEqual(64)
      expect(raw).not.toMatch(/PSC:\\\\|Windows PowerShell/)
    }
    expect(typeof payload.truncated).toBe('boolean')
    // 无 console[]（不包装 console）、无请求/响应体与请求头字段
    expect(payload).not.toHaveProperty('console')
    expect(raw).not.toMatch(/"(body|headers|rawMessage|retry|authorization|token)"\s*:/i)

    // 本地下载保底成功后异步附带 POST（3s 超时 silent；失败不阻断）——
    // body 是 server 作用域裁剪版：resource/UA/protocol 不出浏览器（A1 前端半场）
    await expect.poll(() => postBodies.length).toBe(1)
    const posted = postBodies[0]!
    expect(posted.schemaVersion).toBe(1)
    expect(Array.isArray(posted.entries)).toBe(true)
    expect((posted.entries as unknown[]).length).toBeLessThanOrEqual(50)
    expect(Array.isArray(posted.ws)).toBe(true)
    expect(posted).not.toHaveProperty('resource')
    expect(posted).not.toHaveProperty('truncated')
    // terminalEvents 不出浏览器（P-20261207-2 S2）：client-report Go typed 白名单不加字段
    expect(posted).not.toHaveProperty('terminalEvents')
    const postedPage = posted.page as Record<string, unknown> | undefined
    expect(postedPage).toBeTruthy()
    expect(postedPage).not.toHaveProperty('userAgent')
    expect(postedPage).not.toHaveProperty('protocol')
    expect(postedPage).not.toHaveProperty('serverObservedHost') // 只由服务端回填

    // P-20261127-1：点「导出诊断包」恒先自动 POST 一份**新**快照（不读「点过
    // A 没有」的前端窗口），成功才带 clientReport=1——postBodies 涨到 2；
    // P-20261207-3：终端事件腿同批发送（POST 落账 + 直链携带 terminalEvents=1）
    await section.locator('[data-testid="svclog-diag"]').click()
    await expect.poll(() => postBodies.length, { timeout: 10_000 }).toBe(2)
    await expect.poll(() => termPosted, { timeout: 10_000 }).toBe(1)
    const freshPosted = postBodies[1]!
    expect(freshPosted).not.toHaveProperty('resource') // 与 A 同一 server 作用域通道
    await expect.poll(async () => page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string }[] }).__diagClicks.length),
    { timeout: 10_000 }).toBe(1)
    const clicks = await page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string }[] }).__diagClicks)
    expect(clicks[0]!.href).toContain('clientReport=1')
    expect(clicks[0]!.href).toContain('terminalEvents=1')
  })

  test('POST 失败（route abort）→ A toast「本地已保存」；B 快照上传失败 toast + 直链不带 clientReport、下载不阻断', async ({ page }) => {
    test.setTimeout(120_000)
    await page.route('**/api/system/diagnostics/client-report', (route) => route.abort())
    // 终端事件腿同样 abort（P-20261207-3：双腿独立失败独立降级）
    await page.route('**/api/system/diagnostics/terminal-events', (route) => route.abort())
    await page.route('**/api/system/logs/dates', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: [] }) }))
    await page.route('**/api/system/logs*', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(tailBody('2026-10-24', TAIL_LINES)) }))
    await page.route('**/api/system/diagnostics/export*', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: PROBE_FIXTURE }) }))
    // 导出状态面（P-20261223-2 S4）：先查状态排队 → 直链 → 轮询 lastRun 结局；
    // 在 export* 之后注册防 /export/status 被上面的通配误接
    mockExportStatus(page)
    await page.addInitScript(() => {
      const w = window as unknown as { __diagClicks?: { href: string }[] }
      w.__diagClicks = []
      const origClick = HTMLAnchorElement.prototype.click
      HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
        if (this.href.includes('/api/system/diagnostics/export')) {
          w.__diagClicks!.push({ href: this.href, download: this.download })
          return
        }
        return origClick.call(this)
      }
    })

    const section = await openServerLogs(page)
    const [download] = await Promise.all([
      page.waitForEvent('download'),
      section.locator('[data-testid="svclog-browser-diag"]').click(),
    ])
    // 本地下载保底不受上传失败影响
    expect(download.suggestedFilename()).toMatch(/^browser-diagnostics-[0-9A-Za-z.-]+\.json$/)
    // A 的附带上传失败只 toast「本地已保存」，不阻断
    await expect(page.locator('.n-message').filter({ hasText: '附带进服务端诊断包失败' })).toBeVisible({ timeout: 10_000 })

    // P-20261127-1：点 B 恒先自发新快照——同样 abort → 轻提示「不含浏览器报告」，
    // 直链退化纯服务端包（不带 clientReport=1）照常触发，下载不阻断
    await section.locator('[data-testid="svclog-diag"]').click()
    await expect(page.locator('.n-message').filter({ hasText: '不含浏览器报告' })).toBeVisible({ timeout: 10_000 })
    await expect.poll(async () => page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string }[] }).__diagClicks.length),
    { timeout: 10_000 }).toBe(1)
    const clicks = await page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string }[] }).__diagClicks)
    expect(clicks[0]!.href).toContain('days=3')
    expect(clicks[0]!.href).not.toContain('clientReport')
    expect(clicks[0]!.href).not.toContain('terminalEvents')
  })

  test('终端事件腿 404（旧服务端混版）→ 轻提示不阻断，直链仍带 clientReport=1 不带 terminalEvents（失败隔离只 404 自身）', async ({ page }) => {
    test.setTimeout(120_000)
    await page.route('**/api/system/diagnostics/client-report', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: '{"ok":true}' }))
    // P-20261207-3 偏离声明的混版形态：beta11 之前的服务端无本端点 → 404，
    // 前端 graceful 跳过（与 clientReport 对旧服务端的降级同口径），另一腿
    // 不受牵连
    await page.route('**/api/system/diagnostics/terminal-events', (route) =>
      route.fulfill({ status: 404, contentType: 'application/json', body: '{"err":"notFound"}' }))
    await page.route('**/api/system/logs/dates', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: [] }) }))
    await page.route('**/api/system/logs*', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(tailBody('2026-10-24', TAIL_LINES)) }))
    await page.route('**/api/system/diagnostics/export*', (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: PROBE_FIXTURE }) }))
    // 导出状态面（P-20261223-2 S4）：先查状态排队 → 直链 → 轮询 lastRun 结局；
    // 在 export* 之后注册防 /export/status 被上面的通配误接
    mockExportStatus(page)
    await page.addInitScript(() => {
      const w = window as unknown as { __diagClicks?: { href: string }[] }
      w.__diagClicks = []
      const origClick = HTMLAnchorElement.prototype.click
      HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
        if (this.href.includes('/api/system/diagnostics/export')) {
          w.__diagClicks!.push({ href: this.href, download: this.download })
          return
        }
        return origClick.call(this)
      }
    })

    const section = await openServerLogs(page)
    await section.locator('[data-testid="svclog-diag"]').click()
    // 404 轻提示可见（终端事件腿独享文案），不阻断直链
    await expect(page.locator('.n-message').filter({ hasText: '终端事件上传失败' })).toBeVisible({ timeout: 10_000 })
    await expect.poll(async () => page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string }[] }).__diagClicks.length),
    { timeout: 10_000 }).toBe(1)
    const clicks = await page.evaluate(() =>
      (window as unknown as { __diagClicks: { href: string }[] }).__diagClicks)
    // 快照腿成功 → clientReport=1 保留；终端事件腿 404 → 参数不带，导出照常
    expect(clicks[0]!.href).toContain('clientReport=1')
    expect(clicks[0]!.href).not.toContain('terminalEvents')
  })
})
