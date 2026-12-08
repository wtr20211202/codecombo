import { computed, h, inject, onMounted, onUnmounted, ref, watch } from 'vue'
import type { InjectionKey } from 'vue'
import { useDialog, useMessage } from 'naive-ui'
import { useI18n } from './useI18n'
import { syncApi, syncCredApi } from '../api/domains/sync'
import type { SyncCredStaged, SyncJobSnapshot, SyncPairingStatus, SyncPlan, SyncPlanRow, SyncUnitProgress } from '../api/domains/sync'
import { instanceFetch } from '../api/instanceFetch'
import { useInstanceStore } from '../stores/instance'
import { useProjectStore } from '../stores/project'
import { useUIStateStore } from '../stores/uiState'
import { OPS_SYNC_PROGRESS } from '../utils/opsEvents'
import { copyText } from '../utils/clipboard'
import { formatBytes } from '../utils/bytes'

// 同步中心状态与动作收敛（P-20261127-3 自 SyncCenterPanel.vue 原位搬移）：
// 配对/凭据/项目/计划/执行/进度六域的 refs 与动作，模板呈现拆到
// components/sync/ 五子组件（经 provide/inject 共享本上下文，见 syncCenterKey）。
// 拆移完整性约束：OPS_SYNC_PROGRESS 事件监听与轮询兜底成对挂卸（本文件
// onMounted/onUnmounted 单点）；openCredCeremony 异步仪式链（返回 boolean 的
// 失败路径）整体在案不拆半。

// 对话框内联表单的统一输入样式（useSyncDeliver 同款内联风格；主题变量取色）
export const DIALOG_INPUT_STYLE = 'padding:4px 6px;border:1px solid var(--border-default);border-radius:4px;background:var(--bg-primary);color:var(--text-primary);'

export function useSyncCenter() {
  const { t } = useI18n()
  const message = useMessage()
  const dialog = useDialog()
  const instanceStore = useInstanceStore()
  const projectStore = useProjectStore()
  const uiState = useUIStateStore()

  // ── 方向（常驻指示器 + 文案方向词双保险）──
  const direction = ref<'pull' | 'push'>('push')
  // ── 对端选择（push 多选；pull 取首台）──
  const selectedPeerIds = ref<string[]>([])
  // ── 项目选择与上下文勾选 ──
  const selectedProjectKeys = ref<string[]>([])
  // 上下文默认集：原默认 ['notes']（只带笔记）随 P-20261108-3 笔记单元退役改为
  // 定时任务（同为小 JSON 单元）——服务端 contexts 空 = 全部上下文（含可达数百 MB
  // 的会话单元），默认必须是非空的轻量集
  const DEFAULT_SYNC_CONTEXTS = ['crons']
  // 退役上下文 kind（笔记单元不再随实例同步）：uiState 记忆里的旧值读入即剔除
  const RETIRED_SYNC_CONTEXTS = new Set(['notes', 'notes-multi'])
  /** 上下文集归一：剔除退役 kind；剔除后为空（旧记忆只勾了笔记）回落默认集——
   *  不能让空集被服务端解读成「全部上下文」 */
  function sanitizeContexts(list: string[] | undefined): string[] {
    if (!list?.length) return [...DEFAULT_SYNC_CONTEXTS]
    const kept = list.filter(k => !RETIRED_SYNC_CONTEXTS.has(k))
    return kept.length ? kept : [...DEFAULT_SYNC_CONTEXTS]
  }
  const selectedContexts = ref<string[]>([...DEFAULT_SYNC_CONTEXTS])
  const includeIgnored = ref(false)
  const includeGit = ref(false)
  // 手动携密同步（P-20261024-3）：开关缺省关；勾选即确认对话框 + 服务端核对
  const includeCredentials = ref(false)
  const pairingRows = ref<SyncPairingStatus[]>([])
  const stagedRows = ref<SyncCredStaged[]>([])
  const projectSearch = ref('')

  // ── 数据面 ──
  const loading = ref(false)
  const planning = ref(false)
  const plan = ref<SyncPlan | null>(null)
  const job = ref<SyncJobSnapshot | null>(null)
  const executing = ref(false)
  const lastResult = ref<SyncJobSnapshot | null>(null)

  const remoteInstances = computed(() =>
    instanceStore.instances.filter(i => !i.isLocal && i.status !== 'invalid'),
  )

  // 方向指示器文案：按钮永远带方向词（方案③防拉推搞反的双保险文案侧）
  const directionLabel = computed(() =>
    direction.value === 'pull' ? t('sync.directionPull') : t('sync.directionPush'),
  )
  const mainButtonLabel = computed(() => {
    if (direction.value === 'pull') {
      const peer = peerNameOf(selectedPeerIds.value[0])
      return t('sync.pullButton', { peer })
    }
    return t('sync.pushButton', { count: selectedPeerIds.value.length })
  })

  function peerNameOf(id?: string): string {
    if (!id) return t('sync.noPeer')
    return instanceStore.instances.find(i => i.id === id)?.name ?? id
  }

  // ── 手动携密同步状态（配对/核对/暂存/上次携密）──
  async function loadCredState() {
    try {
      const [pairingRes, stagedRes] = await Promise.all([
        syncCredApi.pairingStatus(),
        syncCredApi.staged(),
      ])
      pairingRows.value = pairingRes.data ?? []
      stagedRows.value = stagedRes.data ?? []
    } catch { /* 携密面读失败静默——非核心数据面 */ }
  }
  function pairingOf(id: string): SyncPairingStatus | undefined {
    return pairingRows.value.find(r => r.instanceId === id)
  }
  // 对端「携密就绪」= 已配对 + 本端已完成首次指纹核对（服务端 credGuard 同口径）
  function credReadyOf(id: string): boolean {
    const r = pairingOf(id)
    return !!r && r.paired && r.certVerified
  }
  function credBadgeOf(id: string): string {
    const r = pairingOf(id)
    if (!r || !r.paired) return t('sync.credUnpaired')
    return r.certVerified ? t('sync.credVerified') : t('sync.credPaired')
  }

  function togglePeer(id: string) {
    const cur = new Set(selectedPeerIds.value)
    if (cur.has(id)) cur.delete(id)
    else {
      if (direction.value === 'pull') cur.clear() // pull 单对端语义
      cur.add(id)
    }
    selectedPeerIds.value = [...cur]
  }

  // ── 项目清单（本端项目 × 账本「上次同步/落后标记」）──
  interface ProjectCard {
    key: string
    projectId: string
    name: string
    path: string
    gitRepo: boolean
    lastSyncedAt?: string
    lastDirection?: string
    behind: boolean // 对端指纹较新（上次方向=push 后本端又变）粗标：有账本且距今小于项目 mtime 检测不可行——以账本时间+方向呈现
  }

  const projectCards = ref<ProjectCard[]>([])
  const ledgerMap = ref<Map<string, { syncedAt: string; direction: string }>>(new Map())

  async function loadProjects() {
    loading.value = true
    try {
      await projectStore.fetchProjects({ silent: true })
      const [manifestRes, ledgerRes] = await Promise.all([
        syncApi.manifest(),
        syncApi.ledger().catch(() => ({ data: [] })),
      ])
      const entries = manifestRes.data?.units ?? []
      // 账本按项目聚合（project 单元基线即项目级「上次同步」）
      ledgerMap.value = new Map()
      for (const e of ledgerRes.data ?? []) {
        if (e.unitKey.startsWith('project:')) {
          ledgerMap.value.set(e.unitKey, { syncedAt: e.syncedAt, direction: e.direction })
        }
      }
      projectCards.value = entries
        .filter(u => u.kind === 'project' && u.exists)
        .map(u => {
          const base = u.key.slice('project:'.length)
          const rec = ledgerMap.value.get(u.key)
          const proj = projectStore.projects.find(p => basename(p.path) === base)
          return {
            key: u.key,
            projectId: proj?.id ?? '',
            name: u.name,
            path: u.path ?? '',
            gitRepo: !!u.gitRepo,
            lastSyncedAt: rec?.syncedAt,
            lastDirection: rec?.direction,
            behind: false,
          }
        })
      if (selectedProjectKeys.value.length === 0) {
        selectedProjectKeys.value = projectCards.value.map(p => p.key)
      }
      const filtered = projectCards.value.filter(p => selectedProjectKeys.value.includes(p.key))
      if (filtered.length > 0) {
        selectedProjectKeys.value = filtered.map(p => p.key)
      }
    } catch {
      message.error(t('sync.loadFailed'))
    } finally {
      loading.value = false
    }
  }

  function basename(p: string): string {
    const n = p.replace(/\\/g, '/').replace(/\/+$/, '')
    const i = Math.max(n.lastIndexOf('/'), 0)
    return i > 0 ? n.slice(i + 1) : n
  }

  const visibleProjects = computed(() => {
    const q = projectSearch.value.trim().toLowerCase()
    if (!q) return projectCards.value
    return projectCards.value.filter(p => p.name.toLowerCase().includes(q) || p.path.toLowerCase().includes(q))
  })

  const allSelected = computed(() =>
    visibleProjects.value.length > 0 && visibleProjects.value.every(p => selectedProjectKeys.value.includes(p.key)),
  )
  function toggleAll() {
    if (allSelected.value) {
      selectedProjectKeys.value = selectedProjectKeys.value.filter(k => !visibleProjects.value.some(p => p.key === k))
    } else {
      const keys = new Set([...selectedProjectKeys.value, ...visibleProjects.value.map(p => p.key)])
      selectedProjectKeys.value = [...keys]
    }
  }

  // 上下文 chips（红线项不在词表——凭据/令牌永不同步，UI 说明区灰显注记；笔记
  // notes/notes-multi 单元随 P-20261108-3 单库化退役，不再提供勾选）
  const contextChips = computed(() => [
    { kind: 'sessions', label: t('sync.ctxSessions') },
    { kind: 'crons', label: t('sync.ctxCrons') },
  ])
  const globalChips = computed(() => [
    { kind: 'snippets', label: t('sync.ctxSnippets') },
    { kind: 'runtimes', label: t('sync.ctxRuntimes') },
    { kind: 'approvals', label: t('sync.ctxApprovals') },
    { kind: 'chains', label: t('sync.ctxChains') },
    { kind: 'uistate', label: t('sync.ctxUIState') },
  ])
  function toggleContext(list: string[], kind: string): string[] {
    return list.includes(kind) ? list.filter(k => k !== kind) : [...list, kind]
  }

  // ── plan ──
  const conflictRows = computed(() => plan.value?.rows.filter(r => r.state === 'conflict') ?? [])
  const actionRows = computed(() => plan.value?.rows.filter(r => r.state !== 'synced') ?? [])
  const selectedRows = computed(() => plan.value?.rows.filter(r => r.selected) ?? [])
  const hasConflictResolutions = ref<Map<string, string>>(new Map())

  async function loadPlan() {
    const peerId = selectedPeerIds.value[0]
    if (!peerId) {
      plan.value = null
      return
    }
    planning.value = true
    hasConflictResolutions.value = new Map()
    try {
      const res = await syncApi.plan({
        instanceId: peerId,
        projectKeys: selectedProjectKeys.value,
        contexts: [...selectedContexts.value, ...globalSelected.value],
      })
      plan.value = res.data ?? null
      if (plan.value?.peerUnsupported) {
        message.warning(t('sync.peerUnsupported', { version: plan.value.peerVersion ?? '?' }))
      } else if (plan.value && !plan.value.peerOnline) {
        message.warning(t('sync.peerOffline'))
      } else if (plan.value?.peerDiskInsufficient) {
        message.error(t('sync.diskInsufficient'))
      }
    } catch {
      message.error(t('sync.planFailed'))
      plan.value = null
    } finally {
      planning.value = false
    }
  }

  const globalSelected = computed(() => globalChips.value.map(c => c.kind).filter(k => selectedContexts.value.includes(k)))

  // 冲突批量三键（全部保留本端/全部取对端/全部跳过）+ 逐项微调
  function resolveAll(side: 'local' | 'peer' | 'skip') {
    const next = new Map(hasConflictResolutions.value)
    for (const row of conflictRows.value) {
      if (side === 'local') next.set(row.key, direction.value === 'push' ? 'local' : 'peer')
      else if (side === 'peer') next.set(row.key, direction.value === 'push' ? 'peer' : 'local')
      else next.set(row.key, 'skip')
      setRowSelected(row, side !== 'skip')
    }
    hasConflictResolutions.value = next
  }
  function resolveOne(row: SyncPlanRow, side: 'local' | 'peer' | 'skip') {
    const next = new Map(hasConflictResolutions.value)
    next.set(row.key, side)
    hasConflictResolutions.value = next
    setRowSelected(row, side !== 'skip')
  }
  function setRowSelected(row: SyncPlanRow, on: boolean) {
    if (!plan.value) return
    const r = plan.value.rows.find(x => x.key === row.key)
    if (r) r.selected = on
  }

  // 单元方向语义：pull 会话只勾 action=pull 行；push 会话只勾 action=push 行
  function rowsForDirection(): { units: string[]; resolutions: Record<string, string> } {
    const units: string[] = []
    const resolutions: Record<string, string> = {}
    for (const row of plan.value?.rows ?? []) {
      if (!row.selected) continue
      if (row.action === direction.value || row.state === 'new') {
        units.push(row.key)
      }
      const res = hasConflictResolutions.value.get(row.key)
      if (res) resolutions[row.key] = res
    }
    return { units, resolutions }
  }

  // ── 执行 ──
  async function execute() {
    if (executing.value) return
    if (selectedPeerIds.value.length === 0) {
      message.warning(t('sync.selectPeerFirst'))
      return
    }
    const { units, resolutions } = rowsForDirection()
    // 携密开关开：units 可以为空（纯凭据档同步——换机最小形态）
    if (units.length === 0 && !includeCredentials.value) {
      message.warning(t('sync.nothingSelected'))
      return
    }
    // 携密确认对话框（发起端仪式第一步：人工显式确认才发起）
    if (includeCredentials.value && !(await confirmCredSync())) return
    executing.value = true
    try {
      const firstPeer = selectedPeerIds.value[0] as string
      const ids = direction.value === 'pull' ? [firstPeer] : [...selectedPeerIds.value]
      const body = {
        instanceIds: ids,
        units,
        resolutions,
        includeIgnored: includeIgnored.value,
        includeGit: includeGit.value,
        includeCredentials: includeCredentials.value,
      }
      if (direction.value === 'pull') await syncApi.pull(body)
      else await syncApi.push(body)
      // 配置记忆（方案③）：方向/项目集/上下文集/目标 → uistate
      void persistPrefs()
      message.success(t('sync.started'))
    } catch (e) {
      const err = e as { message?: string; userMessage?: string }
      const msg: string = err?.message || err?.userMessage || ''
      // 首次携密未核对（服务端稳定标记）：走一次性核对仪式后自动重试
      if (includeCredentials.value && /credential sync requires pairing and fingerprint verification/i.test(msg)) {
        executing.value = false
        const ok = await openCredCeremony(selectedPeerIds.value[0] as string)
        if (ok) { await execute() }
        return
      }
      message.error(t('sync.startFailed'))
    } finally {
      executing.value = false
    }
  }

  // confirmCredSync 携密发起确认（发起端仪式）
  function confirmCredSync(): Promise<boolean> {
    return new Promise((resolve) => {
      const peer = selectedPeerIds.value.length === 1
        ? peerNameOf(selectedPeerIds.value[0])
        : t('sync.pushButton', { count: selectedPeerIds.value.length })
      dialog.warning({
        title: t('sync.credConfirmTitle'),
        content: t('sync.credConfirmBody') + '\n' + (direction.value === 'pull'
          ? t('sync.credConfirmPull', { peer })
          : t('sync.credConfirmPush', { peer })),
        positiveText: t('sync.credInclude'),
        negativeText: t('common.cancel'),
        onPositiveClick: () => resolve(true),
        onNegativeClick: () => resolve(false),
        onClose: () => resolve(false),
      })
    })
  }

  // ── 首次携密核对仪式（一次性；证书指纹短码 + 配对指纹双端对表）──
  async function openCredCeremony(peerId: string): Promise<boolean> {
    const localRow = pairingOf(peerId)
    const ack = ref(false)
    // 对端侧数据经既有实例代理通道取（certinfo 自报指纹 + 在册配对指纹交叉核对；
    // 本端比对数据源 = pairingStatus 行的 pairFp/peerCertFp，见服务端 GetPairingStatus）
    const peerCert = await instanceFetch<{ data?: { certFp?: string; tls?: boolean } }>(peerId, 'GET', '/sync/credentials/certinfo').catch(() => null)
    const peerPairings = await instanceFetch<{ data?: Array<{ pairFp?: string }> }>(peerId, 'GET', '/sync/pairing').catch(() => null)
    const localPairFp = localRow?.pairFp ?? ''
    const peerHasPairFp = !!(peerPairings?.data ?? []).some(r => r.pairFp && r.pairFp === localPairFp)
    const localPinnedCert = localRow?.peerCertFp ?? ''
    const peerSelfCert = peerCert?.data?.certFp ?? ''
    const peerTls = !!peerCert?.data?.tls
    const certComparable = peerTls && !!localPinnedCert && !!peerSelfCert

    return new Promise((resolve) => {
      const mono = (v: string) => h('span', { style: 'font-family:var(--font-mono);font-size:11px;word-break:break-all;' }, v || '—')
      const row = (label: string, left: string, right: string) => h('div', { style: 'display:flex;flex-direction:column;gap:2px;margin-bottom:8px;' }, [
        h('div', { style: 'font-weight:600;' }, label),
        h('div', { style: 'display:flex;gap:12px;' }, [
          h('div', { style: 'flex:1;' }, [h('div', { style: 'color:var(--text-dim);font-size:10px;' }, t('sync.credCeremonyLocalPairFp')), mono(left)]),
          h('div', { style: 'flex:1;' }, [h('div', { style: 'color:var(--text-dim);font-size:10px;' }, t('sync.credCeremonyPeerPairFp')), mono(right)]),
        ]),
      ])
      const content = h('div', { style: 'font-size:12px;display:flex;flex-direction:column;gap:6px;' }, [
        h('div', null, t('sync.credCeremonyIntro')),
        row(t('sync.credCeremonyPairFp'), localPairFp, peerHasPairFp ? localPairFp : ''),
        certComparable
          ? row(t('sync.credCeremonyCertFp'), localPinnedCert, peerSelfCert)
          : h('div', { style: 'color:var(--accent-orange,#d97706);' },
              peerTls ? t('sync.credCeremonyNoCert') : t('sync.credCeremonyNoTls')),
        h('label', { style: 'display:flex;align-items:center;gap:6px;margin-top:4px;' }, [
          h('input', { type: 'checkbox', onChange: (e: Event) => { ack.value = (e.target as HTMLInputElement).checked } }),
          t('sync.credCeremonyAck'),
        ]),
      ])
      dialog.warning({
        title: t('sync.credCeremonyTitle'),
        content: () => content,
        positiveText: t('sync.credCeremonyConfirm'),
        negativeText: t('common.cancel'),
        onPositiveClick: async () => {
          if (!ack.value) {
            message.warning(t('sync.credCeremonyNeedAck'))
            return false
          }
          if (peerTls && !peerHasPairFp) {
            message.error(t('sync.credCeremonyFailed'))
            return false
          }
          if (certComparable && localPinnedCert !== peerSelfCert) {
            message.error(t('sync.credCeremonyFailed'))
            return false
          }
          try {
            await syncCredApi.verify(peerId)
            await loadCredState()
            resolve(true)
          } catch {
            message.error(t('sync.credCeremonyFailed'))
            resolve(false)
          }
        },
        onNegativeClick: () => resolve(false),
        onClose: () => resolve(false),
      })
    })
  }

  // ── 配对管理对话框（生成/录入/解除——与 Token 同屏人工抄录通道）──
  function openPairingDialog(peerId: string) {
    const inst = instanceStore.instances.find(i => i.id === peerId)
    const peerName = inst?.name ?? peerId
    const row = pairingOf(peerId)
    const genCode = ref('')
    const genFp = ref(row?.pairFp ?? '')
    const inputCode = ref('')
    const fpText = (fp: string) => (fp ? fp.replace(/^(.{4})(.{4})(.{4})(.{4})/, '$1-$2-$3-$4…') : '')
    dialog.info({
      title: t('sync.credPairTitle') + ' · ' + peerName,
      content: () => h('div', { style: 'font-size:12px;display:flex;flex-direction:column;gap:10px;' }, [
        h('div', { style: 'color:var(--text-dim);' }, t('sync.credPairIntro')),
        h('div', null, t('sync.credPairFp', { fp: fpText(genFp.value || row?.pairFp || '') })),
        genCode.value
          ? h('div', { style: 'display:flex;flex-direction:column;gap:4px;' }, [
              h('div', { style: 'font-weight:600;' }, t('sync.credPairCodeLabel')),
              h('code', { style: 'font-family:var(--font-mono);font-size:11px;word-break:break-all;background:var(--bg-primary);padding:6px;border-radius:4px;border:1px solid var(--border-default);' }, genCode.value),
              h('button', {
                class: 'sync-chip',
                style: 'align-self:flex-start;',
                onClick: async () => {
                  await copyText(genCode.value)
                  message.success(t('sync.credPairCopied'))
                },
              }, t('sync.credPairCopy')),
            ])
          : h('button', {
              class: 'sync-chip',
              style: 'align-self:flex-start;',
              onClick: async () => {
                try {
                  const r = await syncCredApi.generatePairing(peerId)
                  genCode.value = r.data?.pairingCode ?? ''
                  genFp.value = r.data?.pairFp ?? ''
                  await loadCredState()
                } catch { message.error(t('sync.startFailed')) }
              },
            }, genFp.value ? t('sync.credPairRotate') : t('sync.credPairGenerate')),
        h('label', { style: 'display:flex;flex-direction:column;gap:4px;' }, [
          h('span', { style: 'font-weight:600;' }, t('sync.credPairInputLabel')),
          h('input', {
            value: inputCode.value,
            onInput: (e: Event) => { inputCode.value = (e.target as HTMLInputElement).value },
            placeholder: 'xxxxxxxx-…（64 hex）',
            style: DIALOG_INPUT_STYLE + 'font-family:var(--font-mono);',
          }),
        ]),
        h('div', { style: 'display:flex;gap:8px;' }, [
          h('button', {
            class: 'sync-chip',
            onClick: async () => {
              const code = inputCode.value.trim()
              if (!code) return
              try {
                await syncCredApi.setPairing(peerId, code)
                message.success(t('sync.credPairDone'))
                inputCode.value = ''
                genCode.value = ''
                await loadCredState()
                genFp.value = pairingOf(peerId)?.pairFp ?? ''
              } catch (e) {
                const msg: string = (e as { message?: string })?.message || ''
                message.error(/invalid pairing code/i.test(msg) ? t('sync.credPairInvalid') : t('sync.startFailed'))
              }
            },
          }, t('sync.credPairSet')),
          (genFp.value || row?.pairFp)
            ? h('button', {
                class: 'sync-chip',
                style: 'color:var(--accent-red);',
                onClick: async () => {
                  try {
                    await syncCredApi.clearPairing(peerId)
                    message.success(t('sync.credPairDone'))
                    genFp.value = ''
                    genCode.value = ''
                    await loadCredState()
                  } catch { message.error(t('sync.startFailed')) }
                },
              }, t('sync.credPairClear'))
            : null,
        ]),
      ]),
    })
  }

  // ── 接收端暂存终审 ──
  async function resolveStaged(row: SyncCredStaged, accept: boolean) {
    try {
      const r = await syncCredApi.resolveStaged(row.ticket, accept)
      message.success(accept ? t('sync.credStagedAccepted') + (r.data?.summary ? ' · ' + r.data.summary : '') : t('sync.credStagedRejected'))
    } catch {
      message.error(t('sync.credStagedFailed'))
    }
    await loadCredState()
  }

  async function rerunLast() {
    const prefs = await uiState.getSyncPrefs()
    if (!prefs || !prefs.direction || !prefs.peers?.length) {
      message.info(t('sync.noLastRun'))
      return
    }
    direction.value = prefs.direction
    selectedPeerIds.value = prefs.peers
    selectedProjectKeys.value = prefs.projects ?? []
    selectedContexts.value = sanitizeContexts(prefs.contexts)
    await execute()
  }

  function persistPrefs() {
    void uiState.saveSyncPrefs({
      direction: direction.value,
      peers: [...selectedPeerIds.value],
      projects: [...selectedProjectKeys.value],
      contexts: [...selectedContexts.value],
    })
  }
  const canRerunLast = ref(false)

  // ── 进度（WS 广播 + 轮询兜底；监听挂卸与轮询清理成对，见 onMounted/onUnmounted）──
  let stopPoll: ReturnType<typeof setInterval> | null = null

  function onProgressEvent(e: Event) {
    const detail = (e as CustomEvent).detail as SyncJobSnapshot | undefined
    if (detail) applySnapshot(detail)
  }
  function applySnapshot(snap: SyncJobSnapshot) {
    job.value = snap
    if (snap.outcome !== 'running') {
      lastResult.value = snap
      executing.value = false
    }
  }

  onMounted(async () => {
    await instanceStore.fetchInstances()
    await loadProjects()
    void loadCredState()
    // 配置记忆回放
    const prefs = await uiState.getSyncPrefs()
    if (prefs?.direction) direction.value = prefs.direction
    if (prefs?.peers?.length) selectedPeerIds.value = prefs.peers.filter(id => remoteInstances.value.some(i => i.id === id))
    if (prefs?.projects?.length) selectedProjectKeys.value = prefs.projects
    if (prefs?.contexts?.length) selectedContexts.value = sanitizeContexts(prefs.contexts)
    canRerunLast.value = !!(prefs?.direction && prefs.peers?.length)
    // 进度快照兜底 + WS 广播监听（定时同步清单加载归面板自身 onMounted，与本链无耦合）
    try {
      const res = await syncApi.progress()
      if (res.data) applySnapshot(res.data)
    } catch { /* 读面失败静默 */ }
    window.addEventListener(OPS_SYNC_PROGRESS, onProgressEvent as EventListener)
    stopPoll = setInterval(async () => {
      if (job.value?.outcome === 'running') {
        try {
          const res = await syncApi.progress()
          if (res.data) applySnapshot(res.data)
        } catch { /* 轮询失败保旧 */ }
      }
    }, 2000)
  })
  onUnmounted(() => {
    window.removeEventListener(OPS_SYNC_PROGRESS, onProgressEvent as EventListener)
    if (stopPoll) clearInterval(stopPoll)
  })

  watch([selectedPeerIds, selectedProjectKeys, selectedContexts, direction], () => {
    plan.value = null
    if (selectedPeerIds.value.length > 0) void loadPlan()
  })

  // ── 进度呈现（用户补充注记：百分比/字节/速率/剩余时间 + 单元状态机）──
  const progressPercent = computed(() => {
    if (!job.value || job.value.totalBytes === 0) return 0
    return Math.min(100, Math.round((job.value.sentBytes / job.value.totalBytes) * 100))
  })
  const speedText = computed(() =>
    job.value?.speedBytesPerSec ? `${formatBytes(job.value.speedBytesPerSec)}/s` : t('sync.speedPending'),
  )
  const etaText = computed(() => {
    const eta = job.value?.etaSeconds
    if (!eta || eta <= 0) return ''
    if (eta < 60) return t('sync.etaSec', { n: Math.round(eta) })
    return t('sync.etaMin', { n: Math.round(eta / 60) })
  })
  const runningUnit = computed(() => job.value?.units.find(u => u.state === 'transferring' || u.state === 'enumerating'))
  const resultSummary = computed(() => {
    const r = lastResult.value
    if (!r) return null
    let done = 0, failed = 0, skipped = 0
    for (const u of r.units) {
      if (u.state === 'done') done++
      else if (u.state === 'failed') failed++
      else if (u.state === 'conflict-skipped' || u.state === 'busy-skipped') skipped++
    }
    return { done, failed, skipped }
  })

  function unitStateLabel(u: SyncUnitProgress): string {
    return t(`sync.unitState.${u.state}`)
  }
  function unitStateClass(u: SyncUnitProgress): string {
    switch (u.state) {
      case 'done': return 'is-done'
      case 'failed': return 'is-failed'
      case 'conflict-skipped': return 'is-conflict'
      case 'busy-skipped': return 'is-skipped'
      case 'transferring': case 'enumerating': case 'landing': return 'is-active'
      default: return ''
    }
  }

  const relTime = (iso?: string) => {
    if (!iso) return ''
    const ts = Date.parse(iso)
    if (!Number.isFinite(ts)) return ''
    const diff = Date.now() - ts
    if (diff < 60_000) return t('time.justNow')
    if (diff < 3_600_000) return t('time.minutesAgo', { n: Math.floor(diff / 60_000) })
    if (diff < 86_400_000) return t('time.hoursAgo', { n: Math.floor(diff / 3_600_000) })
    return t('time.daysAgo', { n: Math.floor(diff / 86_400_000) })
  }

  return {
    // 方向与对端选择
    direction, directionLabel, selectedPeerIds, togglePeer, remoteInstances,
    peerNameOf, mainButtonLabel,
    // 配对/携密
    pairingRows, stagedRows, loadCredState, pairingOf, credReadyOf, credBadgeOf,
    openPairingDialog, resolveStaged, includeCredentials,
    // 项目选择
    projectCards, selectedProjectKeys, projectSearch, visibleProjects, allSelected,
    toggleAll, loadProjects, loading,
    // 上下文与开关
    selectedContexts, contextChips, globalChips, toggleContext, includeIgnored, includeGit,
    // 计划与冲突消解
    plan, planning, conflictRows, actionRows, selectedRows, loadPlan,
    resolveAll, resolveOne, setRowSelected,
    // 执行与重跑
    executing, execute, rerunLast, canRerunLast,
    // 进度
    job, progressPercent, speedText, etaText, runningUnit, resultSummary,
    unitStateLabel, unitStateClass,
    // 呈现工具
    relTime,
  }
}

/** 面板壳提供、五子组件注入的共享上下文（agentSidebarTreeShared 同款 provide/inject 模式） */
export type SyncCenterContext = ReturnType<typeof useSyncCenter>
export const syncCenterKey: InjectionKey<SyncCenterContext> = Symbol('sync-center-context')

/** 子组件取同步中心上下文（必须在 SyncCenterPanel 子树内使用） */
export function useSyncCenterContext(): SyncCenterContext {
  const ctx = inject(syncCenterKey)
  if (!ctx) throw new Error('useSyncCenterContext: missing provider (SyncCenterPanel subtree only)')
  return ctx
}
