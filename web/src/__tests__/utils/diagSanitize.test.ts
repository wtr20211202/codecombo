// diagSanitize 的 WS 路径模板测试（P-20261213-1 S2 联动项）：deploy/clone 两族
// WS 随实例走代理后，远程条目的路径模板须与本机形态一致——补
// proxy/:instanceId/deploy/:taskId 与 proxy/:instanceId/clone/:taskId 两行。
// 前置清洗链（sanitizeUrlPath）先剥协议/host/query 再把 proxy 段与 UUID/hex16
// 模板化，WS_SEGMENT_NAMES 在其上补尾部资源段。
import { describe, expect, it } from 'vitest'
import { sanitizeWsPath } from '@/utils/diagSanitize'

const UUID = '0c9cee54-1a2b-4c3d-8e9f-aabbccddeeff'
const TASK_UUID = '123e4567-e89b-12d3-a456-426614174000'

describe('sanitizeWsPath（WS 路径模板，P-20261213-1 代理形态两行）', () => {
  it('本机 deploy/clone 通道：尾部资源段模板化', () => {
    expect(sanitizeWsPath(`ws://host/ws/deploy/${UUID}`)).toBe('/ws/deploy/:taskId')
    expect(sanitizeWsPath(`ws://host/ws/clone/${UUID}`)).toBe('/ws/clone/:taskId')
  })

  it('远程 deploy 通道：proxy/:instanceId/deploy/:taskId（本机同形，仅多实例段）', () => {
    expect(sanitizeWsPath(`ws://host/ws/proxy/${UUID}/deploy/t-9`)).toBe(
      '/ws/proxy/:instanceId/deploy/:taskId',
    )
  })

  it('远程 clone 通道：proxy/:instanceId/clone/:taskId（taskId 为 UUID 也归一）', () => {
    expect(sanitizeWsPath(`ws://host/ws/proxy/${UUID}/clone/${TASK_UUID}`)).toBe(
      '/ws/proxy/:instanceId/clone/:taskId',
    )
  })

  it('既有代理通道不回归（终端/项目族模板不受新行影响）', () => {
    expect(sanitizeWsPath(`ws://host/ws/proxy/${UUID}/terminal/s-1`)).toBe(
      '/ws/proxy/:instanceId/terminal/:id',
    )
    expect(sanitizeWsPath(`ws://host/ws/proxy/${UUID}/projects/p-1`)).toBe(
      '/ws/proxy/:instanceId/projects/:projectId',
    )
  })

  it('query 与 host 一律剥离（token/拓扑不出诊断面）', () => {
    const out = sanitizeWsPath(`ws://10.0.0.9:9990/ws/proxy/${UUID}/clone/${TASK_UUID}?x=1`)
    expect(out).toBe('/ws/proxy/:instanceId/clone/:taskId')
  })
})
