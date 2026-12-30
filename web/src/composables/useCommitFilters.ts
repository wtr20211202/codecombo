import { computed, ref } from 'vue'
import type { Ref } from 'vue'
import { dirLogApi } from '../api/client'

/**
 * 提交列表查询过滤（自 LogView 迁移 + 自 CommitsPanel.vue 抽出）：
 * 作者多选/时间范围走服务端 /log 的 --author(可重复，OR 并集)/--since/--until 参数，目录历史走 dirLog 接口。
 */

/** 候选作者池上限：池只增不减，超大仓库（bot 农场式海量作者）不设界会把
 * 下拉菜单撑出渲染负担——超限后新作者不再入池，已入池保留（保序=最近页优先） */
const AUTHOR_POOL_CAP = 500

export function useCommitFilters(options: {
  projectId: () => string
  loading: Ref<boolean>
  /** 接收查询结果行（目录历史模式），宿主负责写入 commits 并停用分页 */
  onCommits: (rows: any[]) => void
  /** 退出目录模式等场景的整表刷新 */
  refresh: () => Promise<void>
}) {
  const { projectId, loading, onCommits, refresh } = options

  // 作者多选（P-20261208-1）：多作者 OR 并集；数组而非单值——服务端 author
  // 升级为可重复查询参数。tag 自由输入兜底保留（任意作者子串，服务端
  // --fixed-strings 字面匹配；旧正则用法随口径统一退役）
  const authorFilter = ref<string[]>([])
  const dateRange = ref<[number, number] | null>(null)
  const dirPath = ref('')
  const dirActive = ref(false)

  // 候选作者池（P-20261208-1 评审③）：已加载行 distinct 作者**增量累积**而非
  // 派生当前列表——派生池在选中首位作者后列表收窄，其余候选立刻消失（选一失
  // 其余）。切项目/切分支由宿主调 resetKnownAuthors 重建
  const knownAuthors = ref<string[]>([])
  // 成员判定走 Set（增量并入 O(1)），渲染走 ref 数组——双结构避免每次吸收
  // 全量去重扫描
  const authorSeen = new Set<string>()
  function absorbAuthors(rows: Array<{ author?: string }>) {
    for (const r of rows || []) {
      const name = (r?.author || '').trim()
      if (!name || authorSeen.has(name)) continue
      authorSeen.add(name)
      if (knownAuthors.value.length >= AUTHOR_POOL_CAP) continue
      knownAuthors.value.push(name)
    }
  }
  function resetKnownAuthors() {
    authorSeen.clear()
    knownAuthors.value = []
  }
  const authorOptions = computed(() => knownAuthors.value.map(a => ({ label: a, value: a })))

  /** 作者多选 + 时间范围过滤参数（YYYY-MM-DD；author 数组=可重复查询参数 OR 并集） */
  function filterParams(): Record<string, unknown> {
    const p: Record<string, unknown> = {}
    if (authorFilter.value.length > 0) p.author = authorFilter.value
    if (dateRange.value) {
      const fmt = (ts: number) => {
        const d = new Date(ts)
        const pad = (n: number) => String(n).padStart(2, '0')
        return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
      }
      p.since = fmt(dateRange.value[0])
      p.until = fmt(dateRange.value[1])
    }
    return p
  }

  /** 目录历史：按目录查看提交，覆盖当前列表（无分页） */
  async function searchDirLog() {
    if (!projectId()) return
    if (!dirPath.value.trim()) { clearDirLog(); return }
    dirActive.value = true
    loading.value = true
    try {
      const res: any = await dirLogApi.getLog(projectId(), dirPath.value.trim())
      onCommits((res.data || []).map((c: any) => c))
    } catch { /* 拦截器处理 */ }
    finally { loading.value = false }
  }

  function clearDirLog() {
    dirPath.value = ''
    if (dirActive.value) {
      dirActive.value = false
      void refresh()
    }
  }

  return {
    authorFilter, dateRange, dirPath, dirActive,
    knownAuthors, authorOptions, absorbAuthors, resetKnownAuthors,
    filterParams, searchDirLog, clearDirLog,
  }
}
