// 笔记真冲突的严格尾追加三方合并（P-20261205-2）：保存车道 409 分类判为真冲突后
// 的第三判——外部写入若是对祖先正文的「纯尾追加」（agent 沉淀节 / 另一标签页的
// 追加，与 ops 手册 notes-global 约定的写法同构），与本地任意位置的编辑结构上不相
// 交，无需逼人裁决即可无感合并。
//
// 诚实边界（宁可问不瞎合）：只认严格尾追加——外部删除 / 替换 / 改写 / 中段插入
// 一律返回 null 回落冲突条三动作；祖先闸取「server 前缀者中最长」解决祖先陈旧
// （本窗上一发已落盘但响应丢失、agent 在其上追加的形态）。
//
// 输出纪律：local 一字不动（用户刚敲的尾随空格/换行不吞、清空正文的意图不回滚），
// 只在文末追加插入段——分隔换行数 k 归一须同时满足 k≥1（光标处续写不与插入段
// 粘连）与 local 尾随换行数 n1 + k ≥ 2（空行分隔）；ins 自带前导换行时在满足下限
// 前提下尽量保留其自身数量（markdown 沉淀节「\n\n## 标题」的分节空行不失真）。
// \r\n 与 \n 同计一枚换行（计数口径），归一后的分隔换行统一写 \n（码元口径）——
// 故前导扫描须同时返回枚数与消耗码元数，slice 按码元切。
// 纯函数无副作用：不入引擎/组件状态，单测直测数学形态（notesExternalSync 同惯例）。

/** 前导换行扫描：枚数（\r\n 与 \n 同计一枚）+ 消耗的码元数（\r\n 占两码元） */
function scanLeadingNewlines(s: string): { count: number; units: number } {
  let count = 0
  let units = 0
  while (units < s.length) {
    if (s[units] === '\n') { count++; units += 1 }
    else if (s[units] === '\r' && s[units + 1] === '\n') { count++; units += 2 }
    else break
  }
  return { count, units }
}

/** 尾随换行枚数（\r\n 与 \n 同计一枚；裸 \r 不计——现代数据面不出现）。
 *  只进「n1 + k ≥ 2」的枚数算术，不做 slice 切割，无需码元数 */
function countTrailingNewlines(s: string): number {
  let n = 0
  let i = s.length
  while (i > 0 && s[i - 1] === '\n') {
    n++
    i--
    if (i > 0 && s[i - 1] === '\r') i--
  }
  return n
}

/**
 * 三方合并（严格尾追加）：在候选祖先里取「是 server 前缀」者中最长的一个（trimEnd
 * 归一后比对——祖先尾随空白不阻断追加识别），插入段 = server 去掉祖先前缀的剩余；
 * 合并结果 = local 原文 + 归一分隔换行 + 插入段。不可合并返回 null。
 *
 * @param ancestors 候选祖先正文（引擎侧 = 基准祖先正文 + 未确认发送环各发，发送序；
 *                  函数内部 trimEnd，调用方无需预处理）
 * @param server    409 载荷的服务端当前正文
 * @param local     编辑面现值（本地正文）
 * @returns 合并正文；null = 不可合并（无祖先命中 / 插入段无实文）
 */
export function mergeNoteConflict(ancestors: readonly string[], server: string, local: string): string | null {
  // 祖先闸：最长前缀优先——短祖先（如 base）命中时插入段会连带「本窗已落盘但响应
  // 丢失的那一发」的正文，最长祖先把它排除在插入段之外，本地文字不重复。
  // 空串祖先只在显式在列时成立（空库首写）：不得作兜底——否则外部替换（无任何候选
  // 前缀命中）会被误判成「自空追加」而合并，破坏「宁可问不瞎合」边界
  let best: string | null = null
  for (const a of ancestors) {
    const trimmed = a.trimEnd()
    if (!server.startsWith(trimmed)) continue
    if (best === null || trimmed.length > best.length) best = trimmed
  }
  if (best === null) return null // 无候选是 server 前缀：外部删除/替换/中段插入——回落冲突条
  const ins = server.slice(best.length)
  const { count: insLead, units: insLeadUnits } = scanLeadingNewlines(ins)
  const insBody = ins.slice(insLeadUnits)
  if (!insBody) return null // 纯空白/纯换行的外部写入无实文可合并——回落冲突条（诚实边界）
  if (local === '') {
    // 用户清空正文的意图不回滚：只带回外部追加节（去前导换行防篇首空行）
    return insBody
  }
  const n1 = countTrailingNewlines(local)
  // k 归一：≥1 防粘连、n1+k≥2 保空行分隔、其余尽量保留 ins 自带前导换行（枚数）
  const k = Math.max(1, insLead, 2 - n1)
  return local + '\n'.repeat(k) + insBody
}
