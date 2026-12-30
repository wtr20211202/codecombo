// 笔记库领域 API（P-20261107-2 多篇 → P-20261107-5 全局库独立化 → P-20261108-3
// 单库化）：/api/notes 族是唯一笔记库——项目无关的 notepad 库（原「全局库|项目库」
// 双源切换与项目族 /projects/:id/notes(-multi) 端点随单库化退役）。清单只回元数据
// （不内联 content），内容单篇 GET；PUT 可选 baseUpdatedAt 乐观校验（过期 409
// notes.conflict 携 currentContent/currentUpdatedAt）；DELETE 软删（回收站 30 天），
// ?purge=1 彻底删除（agent 令牌服务端硬拒——前端入口同样只对人在场动作开放）。
// 响应泛型按 envprofile/sync 域同款收口（axios 拦截器已解包 HTTP body，断言
// Promise<{data?}> 让消费方统一 res.data 取值）
import api from '../http'
import { instanceApiBase } from '../../utils/directDownload'

/** 单篇笔记完整形态（GET 单篇 / POST 新建 / PUT 保存响应的 data） */
export interface MultiNote {
  id: string
  title: string
  content: string
  createdAt: string
  updatedAt: string
  deletedAt?: string
  deletedBy?: string
  /** 标签（P-20261112-7 S1，≤8 个/1~32 rune/去重保序）；无标签省字段（服务端
   *  omitempty 形态），读面统一归一为空数组 */
  tags?: string[]
  /** 空标题篇区分序号（P-20261210-1，服务端持久分配）：展示「无标题笔记 N」；
   *  0/缺省=未分配（存量旧数据或已命名——命名即释放）。旧服务端不回该字段，
   *  展示回落纯「无标题笔记」（升级兼容：字段加法，旧客户端忽略） */
  untitledSeq?: number
}

/** 默认篇 id（well-known，与服务端 store.DefaultNoteID 同源）：空库时面板合成的
 *  占位篇 id——首写经 PUT /notes/default 由服务端 upsert 落真身 */
export const DEFAULT_NOTE_ID = 'default'

/** 清单条目（元数据面——绝不内联 content） */
export interface MultiNoteMeta {
  id: string
  title: string
  updatedAt: string
  size: number
  deletedAt?: string
  deletedBy?: string
  /** 标签（P-20261112-7 S1 清单携 tags——标签行补全候选与侧栏行数据源）；无标签省字段 */
  tags?: string[]
  /** 空标题篇区分序号（P-20261210-1 清单白名单贯通——tab/侧栏「无标题笔记 N」
   *  数据源）；0/缺省=未分配，展示回落纯「无标题笔记」 */
  untitledSeq?: number
}

/** 笔记库作用域键（与服务端 store.GlobalNotesScope 同值）：notes.updated 广播的
 *  projectId 取此值 = 笔记库已变（字段名沿用多篇时代命名，面板按此值对位） */
export const GLOBAL_NOTES_SCOPE = '_global'

/** 笔记写请求的本窗 nonce 头（P-20261111-4 S1 回声抑制）：写路径成功广播
 *  notes.updated 时服务端经 payload.origin 原样回带，useNotesMulti.onExternalUpdate
 *  收到同 nonce 即跳过——本窗防抖自动保存的回声不再触发整篇重读（textarea 换值
 *  会重置光标/undo 栈打断连续输入）。写请求头名的单一事实源：notesGlobalApi
 *  各写方法与 NotesPanel 的 beforeunload keepalive fetch 共用 */
export const NOTES_ORIGIN_HEADER = 'X-Notes-Origin'

// 本窗 nonce（窗口级非用户级、不持久化——刷新即换新；丢失的代价只是自家多刷
// 一次）。不用 crypto.randomUUID：非安全上下文（LAN http 访问）下为 undefined
// （clipRelay ownClipDeviceId 同款坑），这里只需要窗口内唯一性不需要密码学强度
let originNonce = ''

/** 本窗笔记写入 nonce（惰性生成、页面会话内稳定）：onExternalUpdate 回声判定
 *  与写请求携头同源取值 */
export function notesOriginNonce(): string {
  if (!originNonce) {
    originNonce = `notes-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
  }
  return originNonce
}

/** 测试钩子：重置本窗 nonce（用例间隔离；生产不触达） */
export function resetNotesOriginNonceForTest(): void {
  originNonce = ''
}

/** 写请求统一携本窗 nonce（读路径不广播不携；migration POST 不携——migrated
 *  广播是服务端自发起的作用域级批量并入，消费方恒按外部更新处理） */
function originHeaders(): Record<string, string> {
  return { [NOTES_ORIGIN_HEADER]: notesOriginNonce() }
}

/** 单库化迁移滞留计数（GET /notes/migration；P-20261108-3）：pending = 仍未并入
 *  的旧项目笔记篇数，full = 笔记库已到 100 篇额度（满额中止的主因） */
export interface NotesMigrationStatus {
  pending: number
  full: boolean
}

/** 手动续迁结果（POST /notes/migration）：本轮迁入 / 仍滞留 / 是否再次满额 */
export interface NotesMigrationResult {
  migrated: number
  pending: number
  full: boolean
}

/** 清单拉取参数（P-20261112-7 S3 侧栏标签过滤的拼装面）：trash=1 回收站视图、
 *  tag 按标签服务端过滤（精确匹配，与 trash 可叠加）；都缺省 = 全量在册清单 */
export interface NotesListParams {
  trash?: boolean
  tag?: string
}

/** 笔记库 API（/api/notes 族） */
export const notesGlobalApi = {
  /** 在册篇清单（updatedAt 降序）；{ trash: true } 回收站视图、{ tag } 按标签
   *  服务端过滤（侧栏标签过滤的拉取面，与 trash 参数可叠加）。trash 落到查询串
   *  必须是 1（服务端 c.Query("trash") == "1" 字面比对——true 会序列化成
   *  ?trash=true 而失配），故在此收口映射 */
  list: (params?: NotesListParams) => {
    const query: Record<string, string | number> = {}
    if (params?.trash) query.trash = 1
    if (params?.tag) query.tag = params.tag
    return api.get<{ data: MultiNoteMeta[] }>('/notes', {
      params: Object.keys(query).length > 0 ? query : undefined,
    }) as unknown as Promise<{ data?: MultiNoteMeta[] }>
  },
  /** 新建一篇（id 服务端生成）→ 201；满 100 篇 400 notes.global_limit */
  create: (body: { title?: string; content?: string }) =>
    api.post<{ data: MultiNote }>('/notes', body, { headers: originHeaders() }) as unknown as Promise<{ data: MultiNote }>,
  /** 读单篇 */
  get: (noteId: string) =>
    api.get<{ data: MultiNote }>(`/notes/${noteId}`) as unknown as Promise<{ data: MultiNote }>,
  /** 保存（title 携带即重命名；baseUpdatedAt 携带即乐观校验；tags 携带即整体
   *  替换、省略不动标签——服务端 *[]string 三态：undefined 序列化省字段=nil
   *  不改动，显式 [] 清空，非空整体替换。标签行是全量编辑面，仅标签编辑挂起
   *  时才携 tags——纯内容保存不带，防清掉他窗/他端打的标签）。
   *  silentStatuses: [409]（P-20261205-1）：notes.conflict 是调用方自处置的预期
   *  状态码——引擎保存车道先分类（假冲突静默自愈 / 真冲突挂冲突条三动作），全局
   *  拦截器不再叠红色 toast 与 console.error（错误中心照常入账不标 silent）。
   *  沉淀路径（useNotesDeposit）同用本方法：其 409 重试自有终态 toast，不受损 */
  save: (noteId: string, body: { content: string; title?: string; tags?: string[]; baseUpdatedAt?: string }) =>
    api.put<{ data: MultiNote }>(`/notes/${noteId}`, body, { headers: originHeaders(), silentStatuses: [409] }) as unknown as Promise<{ data: MultiNote }>,
  /** 软删进回收站（幂等） */
  remove: (noteId: string) =>
    api.delete<{ message: string }>(`/notes/${noteId}`, { headers: originHeaders() }) as unknown as Promise<{ message: string }>,
  /** 彻底删除（人侧；不可恢复） */
  purge: (noteId: string) =>
    api.delete<{ message: string }>(`/notes/${noteId}?purge=1`, { headers: originHeaders() }) as unknown as Promise<{ message: string }>,
  /** 回收站恢复（幂等） */
  restore: (noteId: string) =>
    api.post<{ message: string }>(`/notes/${noteId}/restore`, undefined, { headers: originHeaders() }) as unknown as Promise<{ message: string }>,
  /** 单库化迁移滞留计数（只读，面板续迁横幅数据源） */
  migrationStatus: () =>
    api.get<{ data: NotesMigrationStatus }>('/notes/migration') as unknown as Promise<{ data?: NotesMigrationStatus }>,
  /** 手动续迁（满额中止后腾出空间再续；幂等可重复调用） */
  migrate: () =>
    api.post<{ data: NotesMigrationResult }>('/notes/migration') as unknown as Promise<{ data?: NotesMigrationResult }>,
}

/**
 * 单篇保存端点的原始路径（beforeunload keepalive fetch 用——卸载期绕开 axios
 * 拦截链直发，故需自拼前缀；与 notesGlobalApi.save 同址）。前缀经 instanceApiBase
 * （P-20261213-1）：远程上下文下关页尾笔必须落当前实例——裸写 /api 会打到本机
 * 且 noteId 在本机不存在（静默丢失；丢失上界=防抖窗的「尽力而为」边界不变）
 */
export function notesSaveUrl(noteId: string): string {
  return `${instanceApiBase()}/notes/${noteId}`
}
