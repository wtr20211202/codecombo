#!/usr/bin/env node
// 从 Playwright JSON 报告提取失败用例摘要（P-20261226-1 S3）：执行器受阻返回与修复话术的
// 「失败用例名 + 错误首行」结构化来源。e2e-failed-specs.mjs 的同族脚本——那边回答
// 「哪些 spec 失败」（按 spec 文件粒度，全量收尾/裁决用），这边回答「失败在哪」（用例粒度）。
// 用法：node scripts/e2e-failure-summary.mjs <report.json> [...]
// 输出：每支失败用例一行 `FAIL <spec文件>: <用例全名> :: <错误首行>`；无失败输出为空。
// 失败判定与 e2e-failed-specs.mjs 同口径：spec.ok（重试后的最终裁决）=== false 才算失败，
// flaky（首轮失败、重试通过）不算——单看 results[].status 会把 flaky 误收进失败集。
// 报告缺失/损坏只告警不中断（stdout 保持机读纯度；对应 spec 的摘要缺失由调用方判空回落）。
// 结构化优先于正则：调用方不得回退解析 line reporter 文本（真实输出带 ANSI 光标码且
// retries 会重跑，文本不可靠）；本脚本对 message 内嵌的 ANSI 彩色 diff 码一律剥除。
import fs from 'node:fs'

// CSI（颜色/光标）+ OSC（标题串）+ 其余单字节转义；JSON 报告的 message/snippet 内嵌 SGR 码
const ANSI_RE = /\x1b\[[0-9;?]*[A-Za-z]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b./g

function normFile(f) {
  return String(f).replaceAll('\\', '/').replace(/^web\//, '')
}

// 错误首行 = 剥 ANSI 后第一条非空行（message 头行是错误种类与断言描述，细节在后续行）
function firstErrorLine(messages) {
  for (const m of messages) {
    const line = String(m ?? '')
      .replace(ANSI_RE, '')
      .split('\n')
      .map((l) => l.trim())
      .find((l) => l !== '')
    if (line) return line.slice(0, 200)
  }
  return ''
}

// 重试语义：取最后一次带错误的尝试（首轮报错、重试仍败时以末次为准）
function collectErrorMessages(spec) {
  const out = []
  for (const t of spec.tests || []) {
    for (const r of [...(t.results || [])].reverse()) {
      const errs = Array.isArray(r.errors) && r.errors.length ? r.errors : r.error ? [r.error] : []
      for (const e of errs) if (e && e.message) out.push(e.message)
      if (out.length > 0) return out
    }
  }
  return out
}

function walk(suite, fileHint, parentTitles, depth, failed) {
  if (!suite) return
  const file = suite.file ? normFile(suite.file) : fileHint
  const base = file ? file.split('/').pop() : ''
  // 结构层不入用例全名：文件级 suite 的 title 惯等于文件名，项目层 suite（depth 0 无 file）
  // 的 title 是项目名——只收真正的 describe 链，与 playwright 报告的「›」展示一致
  const structural = !suite.title || suite.title === file || suite.title === base || (depth === 0 && !suite.file)
  const titles = structural ? parentTitles : [...parentTitles, String(suite.title)]
  for (const spec of suite.specs || []) {
    if (spec.ok === false) {
      const specFile = spec.file ? normFile(spec.file) : file
      const fullTitle = [...titles, String(spec.title)].join(' › ')
      const errLine = firstErrorLine(collectErrorMessages(spec))
      failed.add(`FAIL ${specFile || '(未知文件)'}: ${fullTitle} :: ${errLine || '(无错误信息)'}`)
    }
  }
  for (const child of suite.suites || []) walk(child, file, titles, depth + 1, failed)
}

const failed = new Set()
for (const p of process.argv.slice(2)) {
  if (!fs.existsSync(p)) {
    console.error(`[e2e-failure-summary] 报告不存在，跳过 ${p}`)
    continue
  }
  try {
    const report = JSON.parse(fs.readFileSync(p, 'utf8'))
    for (const suite of report.suites || []) walk(suite, '', [], 0, failed)
  } catch (err) {
    console.error(`[e2e-failure-summary] 跳过损坏报告 ${p}: ${err.message}`)
  }
}
for (const f of [...failed].sort()) console.log(f)
