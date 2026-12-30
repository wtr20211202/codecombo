#!/usr/bin/env node
// check-dwf.mjs —— 工作流脚本门禁（2026-12-26）
//
// 动因：`.zcode/workflows/*.dwf.ts`（执行器/修复器，强制跟踪）是全部派发的入口，而合并闸的
// 静态复核只覆盖 Go/web 测试面、不编译工作流脚本——脚本改坏的半径＝合并后每一次派发都被
// 编译拒绝（半径是整条流水线，不是单案）。历史三类实案：
//   - CRLF：frontmatter 的 `required: true` 被解析成字符串，派发编译即拒（2026-10-21）；
//   - world.run 命令名经变量转手：非编译期字面量，此后任何新派发编译即拒（2732d508 → 4f728f61）；
//   - 运行体取当前时间戳：可重放性违例，运行时脚本报失败（2732d508 → 787dc326）。
//
// 检查项（对目标仓库 `.zcode/workflows/*.dwf.ts` 逐个）：
//   LF            文件不得含 CR、不得带 BOM；
//   FRONTMATTER   须以 `/* zcode-workflow` 注释块起步并闭合，块内 `required:` 值必须是裸 true/false；
//   SYNTAX        TypeScript 语法诊断；
//   RUN_LITERAL   world.run 的命令名（首参）必须是字符串字面量；RUN_ALIAS：`world.run` 不得存入变量/转手；
//   PHASE_LITERAL phase("...") 的名字必须是字符串字面量；PHASE_STATEMENT：调用必须是独立语句；
//   MODEL_LITERAL model("...") 的 id 必须是字符串字面量；
//   CLOCK         运行体不得取当前时间/随机数（Date.now / Date() / new Date() / performance.now /
//                 Math.random / crypto.randomUUID / crypto.getRandomValues，含存入变量再调用）；
//   TSC           把脚本体包进 async 函数后按 facade 跑 tsc --strict——与真实编译同口径（技能 §16.3：
//                 脚本在函数体内编译；strict；无 Node/web API——process/fetch/fs 类型不存在即报错；
//                 declare/import/export 在函数体内非法）。facade 取内置最小桩（手写，见 FACADE_STUB），
//                 本地存在完整快照 .goal-enhance/dwf-facade.d.ts 时改用快照。
//
// 用法：
//   node scripts/check-dwf.mjs [repo-dir]                 检查目标仓库（缺省＝本脚本所在仓库；编排器合并前传 worktree 路径）
//   node scripts/check-dwf.mjs --no-tsc [repo-dir]        只跑轻量项，不跑类型检查
//   node scripts/check-dwf.mjs --facade-from <SKILL.md>   把 dynamic-workflows 技能 SKILL.md 的 facade 声明块截取为
//                                                        完整快照 .goal-enhance/dwf-facade.d.ts（git 忽略、不入库），随后照常检查
//   node scripts/check-dwf.mjs --self-test                场景自测（系统临时目录，不碰仓库内脚本）
// 输出：stdout 机读行 DWF_FILE_OK / DWF_FILE_FAIL <文件>:<行> <项> <说明> / 末行 DWF_CHECK_OK|DWF_CHECK_FAIL；
//   退出码 0=全过 / 1=有红 / 2=用法或前提缺失（typescript 依赖）。
// 依赖：web/node_modules/typescript（随前端依赖安装）。零副作用：只读目标仓库，临时文件落系统临时目录并即删
//   （--facade-from 除外：它只写 .goal-enhance/dwf-facade.d.ts 这一个本地文件）。
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { spawnSync } from 'node:child_process'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const home = path.resolve(here, '..')
const WRAP = 'async function __workflow_script__() {'
// 取当前时间/随机数的来源——可重放的运行容不下它们（技能 §16.3：Date.now()/Math.random() 编译即败；
// 本表把同族调用一并列出，类型检查之外多一道带行号的显式提示）
const CLOCK_CALLS = new Set([
  'Date.now',
  'performance.now',
  'Math.random',
  'crypto.randomUUID',
  'crypto.getRandomValues',
])
// 运行体的全局成员名——tsc 报「找不到名称」且落在这个表里，说明用到了内置桩之外的 facade 成员
const FACADE_NAMES = new Set(['agent', 'args', 'artifact', 'channel', 'files', 'future', 'git', 'hole', 'log', 'model', 'phase', 'report', 'run', 'world'])
const MAX_REPORT_PER_FILE = 30
// 内置最小 facade 桩——工作流运行体用到的全局声明，签名对照 dynamic-workflows 技能 §16.2（说明文字为本仓自写）。
// 刻意只收手写的这几个成员、不把技能文档原文抄进仓库（来源许可以本仓许可纪律论不明的素材不入库）；
// 脚本用到桩外成员时 tsc 会报「找不到名称」并附提示：手写补进本桩，或用 --facade-from 生成本地完整快照。
const FACADE_STUB = [
  '// check-dwf 内置 facade 桩（手写）：仅覆盖工作流脚本用到的全局成员。',
  'interface PendingAsk<T> extends PromiseLike<T> {}',
  'interface Subagent {',
  '  ask<T = string>(instructions: string): PendingAsk<T>;',
  '}',
  'interface SubagentPersona {',
  '  system?: string;',
  '  model?: string;',
  '  budget?: { webSearch?: number };',
  '}',
  'declare function agent(name?: string, persona?: string | SubagentPersona): Subagent;',
  'declare const args: Readonly<Record<string, unknown>>;',
  'declare function log(message: string): void;',
  'declare function phase(name: string): void;',
  'declare function model(id: string): { readonly modelRef: never };',
  'interface CommandResult {',
  '  exitCode: number;',
  '  stdout: string;',
  '  stderr: string;',
  '}',
  'declare const world: {',
  '  run(cmd: string, argv?: string[], opts?: { timeoutMs?: number; output?: "full" | "discard" | { tail: number } }): Promise<CommandResult>;',
  '};',
].join('\n')

function usage(message) {
  console.log(`DWF_CHECK_USAGE ${message ? message + '；' : ''}node scripts/check-dwf.mjs [repo-dir] [--no-tsc] | --facade-from <SKILL.md> | --self-test`)
  process.exit(2)
}

function parseArgs(argv) {
  const o = { repo: null, tsc: true, facadeFrom: null, selfTest: false }
  for (let i = 0; i < argv.length; i += 1) {
    const a = argv[i]
    if (a === '--no-tsc') o.tsc = false
    else if (a === '--self-test') o.selfTest = true
    else if (a === '--facade-from') o.facadeFrom = argv[++i]
    else if (a.startsWith('-')) usage(`未知参数 ${a}`)
    else if (o.repo === null) o.repo = a
    else usage('仓库路径只传一个')
  }
  if (o.facadeFrom !== null && o.facadeFrom === undefined) usage('--facade-from 缺路径')
  return o
}

function loadTypeScript() {
  const lib = path.join(home, 'web', 'node_modules', 'typescript', 'lib', 'typescript.js')
  try {
    return { ts: createRequire(import.meta.url)(lib), tscBin: path.join(path.dirname(lib), '..', 'bin', 'tsc') }
  } catch (e) {
    console.log(`DWF_CHECK_PREREQ_MISSING ${path.relative(home, lib).replace(/\\/g, '/')}（${e.code ?? e.message}）——先在 web/ 下安装前端依赖`)
    process.exit(2)
  }
}

// ---- 各检查项 ----

function checkBytes(buf) {
  const problems = []
  if (buf.includes(0x0d)) {
    problems.push({ code: 'LF', line: 1, msg: '文件含 CR（CRLF）——.dwf.ts 必须保持 LF：CRLF 会让 frontmatter 的 required: true 被解析成字符串，全部派发编译即拒（2026-10-21 实案）' })
  }
  if (buf.length >= 3 && buf[0] === 0xef && buf[1] === 0xbb && buf[2] === 0xbf) {
    problems.push({ code: 'LF', line: 1, msg: '文件带 UTF-8 BOM——frontmatter 须从首字节起是 `/* zcode-workflow`' })
  }
  return problems
}

function checkFrontmatter(text) {
  if (!text.startsWith('/* zcode-workflow')) {
    return [{ code: 'FRONTMATTER', line: 1, msg: '须以 `/* zcode-workflow` frontmatter 注释块开头' }]
  }
  const end = text.indexOf('*/')
  if (end < 0) return [{ code: 'FRONTMATTER', line: 1, msg: 'frontmatter 注释块没有闭合的 `*/`' }]
  const problems = []
  text.slice(0, end).split('\n').forEach((l, i) => {
    const m = /^\s*required\s*:\s*(.*?)\s*$/.exec(l)
    if (m && !/^(true|false)$/.test(m[1])) {
      problems.push({ code: 'FRONTMATTER', line: i + 1, msg: `frontmatter 的 \`required: ${m[1]}\`——值必须是裸 true/false（带引号或尾随字符都会被当成字符串）` })
    }
  })
  return problems
}

// AST 级作者规则：命令名/阶段名/模型 id 的字面量要求与「禁取当前时间/随机数」
function checkAst(ts, sf) {
  const problems = []
  const callees = new Set()
  const collect = (node) => {
    if (ts.isCallExpression(node) || ts.isNewExpression(node)) callees.add(node.expression)
    ts.forEachChild(node, collect)
  }
  collect(sf)

  const lineOf = (node) => sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1
  const dotted = (node) =>
    ts.isPropertyAccessExpression(node) && ts.isIdentifier(node.expression)
      ? `${node.expression.text}.${node.name.text}`
      : ts.isIdentifier(node)
        ? node.text
        : ''
  const isTextLiteral = (node) => !!node && (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node))
  const noArgs = (node) => node.arguments === undefined || node.arguments.length === 0
  const add = (code, node, msg) => problems.push({ code, line: lineOf(node), msg })

  const walk = (node) => {
    // world.run 被存入变量/转手：不再是编译期命令集的一部分
    if (
      ts.isPropertyAccessExpression(node) &&
      dotted(node) === 'world.run' &&
      !callees.has(node)
    ) {
      add('RUN_ALIAS', node, '`world.run` 不得存入变量或转手——必须以 `world.run("命令字面量", …)` 直接调用')
    }
    // 取时间/随机数的成员被存入变量再调用：同等违例
    if (ts.isPropertyAccessExpression(node) && CLOCK_CALLS.has(dotted(node)) && !callees.has(node)) {
      add('CLOCK', node, `\`${dotted(node)}\` 不得存入变量或转手——可重放的运行容不下当前时间/随机数`)
    }
    if (ts.isNewExpression(node)) {
      if (ts.isIdentifier(node.expression) && node.expression.text === 'Date' && noArgs(node)) {
        add('CLOCK', node, '`new Date()` 取当前时间——可重放的运行容不下它（要时间就让 world.run 里的命令去取）')
      }
    }
    if (ts.isCallExpression(node)) {
      const name = dotted(node.expression)
      const first = node.arguments[0]
      if (name === 'world.run' && !isTextLiteral(first)) {
        add('RUN_LITERAL', node, 'world.run 的命令名（首参）必须是字符串字面量——运行期值放进 args 数组，不要插进命令名')
      }
      if (name === 'phase') {
        if (!isTextLiteral(first)) add('PHASE_LITERAL', node, 'phase("...") 的名字必须是字符串字面量')
        if (!ts.isExpressionStatement(node.parent)) add('PHASE_STATEMENT', node, 'phase("...") 必须是独立语句（不能嵌进表达式、条件或赋值）')
      }
      if (name === 'model' && !isTextLiteral(first)) add('MODEL_LITERAL', node, 'model("...") 的 id 必须是字符串字面量')
      if (CLOCK_CALLS.has(name)) add('CLOCK', node, `\`${name}()\` 取当前时间/随机数——可重放的运行容不下它（要时间就让 world.run 里的命令去取）`)
      if (name === 'Date' && noArgs(node)) add('CLOCK', node, '`Date()` 取当前时间——可重放的运行容不下它')
    }
    ts.forEachChild(node, walk)
  }
  walk(sf)
  return problems
}

// 语法诊断走单文件转译（公开 API、免建 Program）；语义/类型错误由下一项 tsc 兜
function checkSyntax(ts, sf, text) {
  const { diagnostics = [] } = ts.transpileModule(text, {
    reportDiagnostics: true,
    compilerOptions: { target: ts.ScriptTarget.ES2022 },
  })
  return diagnostics.map((d) => ({
    code: 'SYNTAX',
    line: d.start === undefined ? 1 : sf.getLineAndCharacterOfPosition(d.start).line + 1,
    msg: ts.flattenDiagnosticMessageText(d.messageText, ' '),
  }))
}

// 把脚本体包进 async 函数（与真实编译同形），连同 facade 交给 tsc --strict
function checkTsc(tscBin, text, facade) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'check-dwf-'))
  try {
    fs.writeFileSync(path.join(dir, 'facade.d.ts'), facade)
    fs.writeFileSync(path.join(dir, 'probe.ts'), `${WRAP}\n${text}\n}\n`)
    const r = spawnSync(
      process.execPath,
      [tscBin, '--noEmit', '--strict', '--target', 'es2022', '--lib', 'esnext', '--skipLibCheck', 'probe.ts', 'facade.d.ts'],
      { cwd: dir, encoding: 'utf8' },
    )
    if (r.error) throw r.error
    const problems = []
    // Windows 下 tsc 输出带 \r，先剥掉——否则行尾的 \r 会让 `(.*)$` 匹配失败、行号全部落空
    for (const line of `${r.stdout}\n${r.stderr}`.replace(/\r/g, '').split('\n')) {
      // 首行是包装函数头：脚本行号＝探针行号 − 1
      const m = /probe\.ts\((\d+),(\d+)\): error (TS\d+): (.*)$/.exec(line)
      if (!m) continue
      let msg = `${m[3]}: ${m[4]}`
      const missing = /Cannot find name '(\w+)'/.exec(m[4])
      if (missing && FACADE_NAMES.has(missing[1])) {
        msg += `——「${missing[1]}」不在内置 facade 桩里：手写补进 scripts/check-dwf.mjs 的 FACADE_STUB，或 node scripts/check-dwf.mjs --facade-from <技能目录>/SKILL.md 生成本地完整快照`
      }
      problems.push({ code: 'TSC', line: Math.max(1, Number(m[1]) - 1), msg })
    }
    if (r.status !== 0 && problems.length === 0) {
      problems.push({ code: 'TSC', line: 1, msg: `tsc 退出码 ${r.status}：${`${r.stdout} ${r.stderr}`.trim().slice(0, 400)}` })
    }
    return problems
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
}

function checkText(ts, tscBin, file, text, { tsc = true, facade = FACADE_STUB } = {}) {
  const sf = ts.createSourceFile(file, text, ts.ScriptTarget.ES2022, true, ts.ScriptKind.TS)
  let problems = [...checkBytes(Buffer.from(text, 'utf8')), ...checkFrontmatter(text), ...checkSyntax(ts, sf, text), ...checkAst(ts, sf)]
  if (tsc) problems.push(...checkTsc(tscBin, text, facade))
  problems.sort((a, b) => a.line - b.line || a.code.localeCompare(b.code))
  return problems
}

function checkRepo(ts, tscBin, repo, { tsc = true, facade = FACADE_STUB, facadeSrc = 'stub' } = {}) {
  const dir = path.join(repo, '.zcode', 'workflows')
  const names = fs.existsSync(dir) ? fs.readdirSync(dir).filter((f) => f.endsWith('.dwf.ts')).sort() : []
  let bad = 0
  for (const name of names) {
    const file = path.join(dir, name)
    const rel = `.zcode/workflows/${name}`
    const problems = checkText(ts, tscBin, file, fs.readFileSync(file, 'utf8'), { tsc, facade })
    if (problems.length === 0) {
      console.log(`DWF_FILE_OK ${rel}${tsc ? '' : ' (tsc skipped)'}`)
      continue
    }
    bad += 1
    for (const p of problems.slice(0, MAX_REPORT_PER_FILE)) console.log(`DWF_FILE_FAIL ${rel}:${p.line} ${p.code} ${p.msg}`)
    if (problems.length > MAX_REPORT_PER_FILE) console.log(`DWF_FILE_FAIL ${rel} …另有 ${problems.length - MAX_REPORT_PER_FILE} 项`)
  }
  if (bad > 0) console.log(`DWF_CHECK_FAIL files=${names.length} bad=${bad}`)
  else console.log(`DWF_CHECK_OK files=${names.length} tsc=${tsc ? 'on' : 'off'} facade=${facadeSrc}`)
  return bad > 0 ? 1 : 0
}

// ---- facade 完整快照（本地文件，不入库）----

function facadeFromSkill(skillMd) {
  let source
  try {
    source = fs.readFileSync(skillMd, 'utf8')
  } catch (e) {
    usage(`读不到技能文档 ${skillMd}（${e.code ?? e.message}）`)
  }
  const from = source.indexOf('<!-- facade-dts:start -->')
  const to = source.indexOf('<!-- facade-dts:end -->')
  if (from < 0 || to < from) usage('技能文档里找不到 facade-dts 标记块')
  let block = source.slice(from, to)
  const fenceOpen = block.indexOf('```ts')
  const fenceClose = block.lastIndexOf('```')
  if (fenceOpen < 0 || fenceClose <= fenceOpen) usage('facade 标记块里找不到 ts 代码围栏')
  block = block.slice(fenceOpen + 4, fenceClose).replace(/^\r?\n/, '').replace(/\r\n/g, '\n').replace(/\s+$/, '\n')
  const file = path.join(home, '.goal-enhance', 'dwf-facade.d.ts')
  fs.mkdirSync(path.dirname(file), { recursive: true })
  fs.writeFileSync(file, block)
  console.log(`DWF_FACADE_REFRESHED lines=${block.split('\n').length - 1} file=.goal-enhance/dwf-facade.d.ts（本地，不入库）`)
}

// ---- 场景自测（用内置桩，测的就是缺省路径）----

function selfTest(ts, tscBin) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'check-dwf-selftest-'))
  const file = path.join(root, 'sample.dwf.ts')
  const GOOD = `/* zcode-workflow
description: 自测样例
args:
  port:
    type: number
    description: 实例端口
    required: true
*/
interface Answer {
  ok: boolean;
}
phase("自测阶段");
const worker = agent("自测工人");
const answer = await worker.ask<Answer>(\`检查端口 \${String(args.port)}\`);
const res = await world.run("node", ["-e", \`process.exit(\${answer.ok ? 0 : 1})\`], { timeoutMs: 60000 });
log(\`exit=\${res.exitCode}\`);
return { status: res.exitCode === 0 ? "done" : "blocked" };
`
  const before = (extra) => GOOD.replace('return { status:', () => `${extra}\nreturn { status:`)
  // want=必须命中的检查项；at=[检查项, 行号]=该项必须报在这个行号上（防行号映射整体漂移却「命中即过」）
  const cases = [
    { name: 'T01 合规脚本全过', text: GOOD, want: [] },
    { name: 'T02 命令名用无插值模板字面量同样合规', text: GOOD.replace('world.run("node",', 'world.run(`node`,'), want: [] },
    { name: 'T03 CRLF', text: GOOD.replace(/\n/g, '\r\n'), want: ['LF'] },
    { name: 'T04 BOM', text: `\uFEFF${GOOD}`, want: ['LF'] },
    { name: 'T05 缺 frontmatter', text: GOOD.slice(GOOD.indexOf('*/') + 2), want: ['FRONTMATTER'] },
    { name: 'T06 required 带引号', text: GOOD.replace('required: true', 'required: "true"'), want: ['FRONTMATTER'], at: ['FRONTMATTER', 7] },
    { name: 'T07 语法错误', text: GOOD.replace('log(`exit=${res.exitCode}`);', 'log(`exit=${res.exitCode`'), want: ['SYNTAX'] },
    { name: 'T08 world.run 命令名经变量转手', text: before('const cmd = "node";').replace('world.run("node",', 'world.run(cmd,'), want: ['RUN_LITERAL'], at: ['RUN_LITERAL', 15] },
    { name: 'T09 world.run 命令名带插值', text: GOOD.replace('world.run("node",', 'world.run(`node${""}`,'), want: ['RUN_LITERAL'] },
    { name: 'T10 world.run 存入变量', text: before('const aliasRun = world.run;'), want: ['RUN_ALIAS'], at: ['RUN_ALIAS', 17] },
    { name: 'T11 Date.now', text: before('const now = Date.now();'), want: ['CLOCK'], at: ['CLOCK', 17] },
    { name: 'T12 new Date()', text: before('const today = new Date();'), want: ['CLOCK'] },
    { name: 'T13 Math.random', text: before('const r = Math.random();'), want: ['CLOCK'] },
    { name: 'T14 Date.now 存入变量', text: before('const clock = Date.now;'), want: ['CLOCK'] },
    { name: 'T15 new Date(固定参数) 不算取当前时间', text: before('const epoch = new Date(2026, 0, 1);'), want: [] },
    { name: 'T16 phase 名经变量', text: before('const stage = "x";').replace('phase("自测阶段");', 'phase(stage);'), want: ['PHASE_LITERAL'], at: ['PHASE_LITERAL', 12] },
    { name: 'T17 phase 嵌进表达式', text: GOOD.replace('log(`exit=${res.exitCode}`);', 'log(String(phase("内嵌")));'), want: ['PHASE_STATEMENT'] },
    { name: 'T18 model id 经变量', text: before('const mid = "x"; const m = model(mid);'), want: ['MODEL_LITERAL'] },
    { name: 'T19 类型错误（行号须精确到出错行）', text: before('const n: number = "不是数字";'), want: ['TSC'], at: ['TSC', 17] },
    { name: 'T20 用 Node API（process）', text: before('const x = process.env.PATH;'), want: ['TSC'] },
    { name: 'T21 函数体内 declare', text: before('declare const ambient: string;'), want: ['TSC'] },
    { name: 'T22 函数体内 import', text: before('import * as nodeFs from "node:fs";'), want: ['TSC'], at: ['TSC', 17] },
    { name: 'T23 注释与提示词字符串里的 Date.now 不误报', text: GOOD.replace('log(`exit=${res.exitCode}`);', '// 这里只是注释：Date.now()\nlog(`提示词里提到 Date.now() 与 Math.random() 也不是调用`);'), want: [] },
    { name: 'T24 用到桩外 facade 成员（git）须报错并附提示', text: before('const st = await git.status();'), want: ['TSC'] },
  ]
  let failed = 0
  try {
    for (const c of cases) {
      const got = checkText(ts, tscBin, file, c.text)
      const codes = new Set(got.map((p) => p.code))
      const missing = c.want.filter((w) => !codes.has(w))
      const misplaced = c.at && !got.some((p) => p.code === c.at[0] && p.line === c.at[1]) ? [`${c.at[0]} 应在第 ${c.at[1]} 行`] : []
      // 期望全过的用例不得有任何项；期望命中的用例只断言目标项存在（其余项属连带，如 T07 语法错连带类型错）
      const unexpected = c.want.length === 0 && got.length > 0 ? got.map((p) => `${p.code}@${p.line}`) : []
      if (missing.length || unexpected.length || misplaced.length) {
        failed += 1
        console.log(`SELF_TEST_FAIL ${c.name}——缺 ${JSON.stringify(missing)} 错位 ${JSON.stringify(misplaced)} 多 ${JSON.stringify(unexpected)}；实得 ${JSON.stringify(got.map((p) => `${p.code}@${p.line}`))}`)
      }
    }
    // T24 附带断言：桩外成员的报错须带处置提示
    const hint = checkText(ts, tscBin, file, before('const st = await git.status();')).some((p) => p.code === 'TSC' && p.msg.includes('不在内置 facade 桩里'))
    if (!hint) {
      failed += 1
      console.log('SELF_TEST_FAIL T24 提示缺失——桩外 facade 成员的报错应附「手写补桩或 --facade-from」提示')
    }
  } finally {
    fs.rmSync(root, { recursive: true, force: true })
  }
  if (failed > 0) {
    console.log(`SELF_TEST_FAIL cases=${cases.length} failed=${failed}`)
    process.exit(1)
  }
  console.log(`SELF_TEST_OK cases=${cases.length}`)
}

// ---- 入口 ----

function main() {
  const o = parseArgs(process.argv.slice(2))
  const { ts, tscBin } = loadTypeScript()
  if (o.selfTest) return selfTest(ts, tscBin)
  if (o.facadeFrom !== null) facadeFromSkill(o.facadeFrom)
  let facade = FACADE_STUB
  let facadeSrc = 'stub'
  const local = path.join(home, '.goal-enhance', 'dwf-facade.d.ts')
  if (fs.existsSync(local)) {
    facade = fs.readFileSync(local, 'utf8')
    facadeSrc = 'full'
  }
  process.exit(checkRepo(ts, tscBin, path.resolve(o.repo ?? home), { tsc: o.tsc, facade, facadeSrc }))
}

main()
