import 'axios'

declare module 'axios' {
  interface AxiosRequestConfig {
    /** 后台/轮询请求：失败时不弹提示，仅写 Console */
    silent?: boolean
    /** 调用方自处置的预期状态码（P-20261205-1）：仅对这些状态码抑制全局 toast 与
     * console.error；错误中心照常入账且不标 silent（诊断导出口径不受影响）——
     * 与整请求 silent 的区别：silent 会把条目标 silent、诊断导出默认滤除 silent
     * 4xx，丢真实故障线索 */
    silentStatuses?: number[]
    /** 关键路径专属 i18n key：覆盖分类兜底文案 */
    errorLabel?: string
  }
}
