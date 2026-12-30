import { test, expect } from '@playwright/test'
import { fixedLocale, gotoAndUnlock, projectCardByName } from '../../tests/helpers'
import { API_BASE } from '../../tests/api-base'

/**
 * 系统监控内存资源卡 E2E（P-20261212-1）：
 *   - 指标卡区出现「进程常驻内存」（RSS 真实占用口径，替代误导性「进程内存」/
 *     MemStats.Sys 申请总量）且非 —（resources.process.rssMB 有值）
 *   - 整机内存卡出现（独立 .sysmon-memory 根类）且非 —（resources.machine
 *     有值：e2e 实例即真机，proc/GlobalMemoryStatusEx 可读）；档位/百分比与
 *     /api/system/health 的 resources 同源
 *   - 趋势线恒两条（存活堆 + 进程常驻）
 * 阈值通知在 e2e 造不出真实水位且 e2e 实例 CC_MEM_WATCH=off（scripts/
 * e2e-restart.sh），走 Go 单测造数据（server/api/system/resources_test.go）。
 */

interface InstanceHealthShape {
  resources?: {
    process?: { rssMB: number } | null
    machine?: { usedMB: number; totalMB: number; usedPercent: number; level: string } | null
  } | null
}

async function openMonitor(page: import('@playwright/test').Page) {
  await fixedLocale(page)
  await gotoAndUnlock(page, `${API_BASE}/`)
  await projectCardByName(page, 'simple-coding').first().click()
  await page.waitForURL('**/project')
  await page.locator('.rail-btn[title="设置"]').click()
  await expect(page.locator('.n-modal.settings-modal')).toBeVisible({ timeout: 3000 })
  await page.locator('[data-testid="settings-nav-monitor"]').click()
  await expect(page.locator('.sysmon')).toBeVisible({ timeout: 3000 })
}

test('进程常驻内存卡：resources.process.rssMB 同源且非 —', async ({ page, request }) => {
  await openMonitor(page)

  const rssItem = page.locator('.sysmon-item', { hasText: '进程常驻内存' })
  await expect(rssItem).toBeVisible()
  await expect(rssItem.locator('.sysmon-value')).not.toHaveText('—')

  // 服务端数据源：RSS 有正值（进程至少占几 MB 常驻）
  const res = await request.get(`${API_BASE}/api/system/health`)
  expect(res.ok()).toBeTruthy()
  const health = (await res.json()) as InstanceHealthShape
  const rssMB = health.resources?.process?.rssMB
  expect(rssMB, 'resources.process.rssMB 应有值（健康端点现采 RSS）').toBeGreaterThan(0)
})

test('整机内存卡：resources.machine 同源渲染（档位/百分比），非 —', async ({ page, request }) => {
  await openMonitor(page)

  const card = page.locator('[data-testid="sysmon-memory"]')
  await expect(card).toBeVisible()
  // 真机环境必有整机内存：不出「—」空态，出水位条
  const row = card.locator('.sysmon-memory-row')
  await expect(row).toBeVisible()

  const res = await request.get(`${API_BASE}/api/system/health`)
  expect(res.ok()).toBeTruthy()
  const health = (await res.json()) as InstanceHealthShape
  const machine = health.resources?.machine
  expect(machine, 'resources.machine 应有值').toBeTruthy()
  if (!machine) return

  await expect(row).toHaveAttribute('data-level', machine.level)
  await expect(card.locator('.sysmon-memory-pct')).toHaveText(`${machine.usedPercent.toFixed(1)}%`)
})

test('趋势线恒两条（存活堆 + 进程常驻）', async ({ page }) => {
  await openMonitor(page)

  const lines = page.locator('.sysmon-trend .trend-line')
  if ((await lines.count()) === 0) {
    await expect(page.locator('.sysmon-trend-empty')).toBeVisible()
  }
  // 手动刷新补样本至两点 → 折线出现且恰两条（不因 rss 换源增减系列）
  const refreshBtn = page.locator('.sysmon').getByRole('button', { name: '刷新' })
  await expect.poll(async () => {
    if ((await lines.count()) < 2) await refreshBtn.click()
    return lines.count()
  }, { timeout: 15000 }).toBe(2)
  const rssPoints = await page.locator('.sysmon-trend .trend-line-rss').getAttribute('points')
  expect(rssPoints, '进程常驻折线应有采样点').toBeTruthy()
})
