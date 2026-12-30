import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, type Component } from 'vue'
import { mount, type VueWrapper } from '@vue/test-utils'
import DshConsoleView from '../../components/tools/DshConsoleView.vue'

/**
 * dsh 控制台版本检查错峰（P-20261223-7）：挂载不再立即查版本（原 onMounted
 * 与 iframe 启动同时开跑，服务端 /versions 现跑的 npm/node 子进程与 dsh 冷
 * 启动抢资源）——改为 iframe load 与 8s 兜底二者先到者触发一次。
 * 本 spec 只钉时序：挂载零请求 → load 触发一次 → 重复 load 不重复触发（待查
 * 标记消费 + composable 新鲜窗口双层守卫）→ 无 load 时 8s 兜底触发。
 */

const settingsApiMock = vi.hoisted(() => ({
  dshToolInfo: vi.fn(),
  dshTargetsList: vi.fn(async () => ({ data: [] })),
  dshVersions: vi.fn(),
}))

vi.mock('../../api/client', () => ({ settingsApi: settingsApiMock }))

// useMessage 依赖 NMessageProvider 注入（jsdom 无 provider 会抛错）
vi.mock('naive-ui', async () => {
  const actual = await vi.importActual('naive-ui')
  return {
    ...(actual as object),
    useMessage: () => ({ success: vi.fn(), error: vi.fn(), warning: vi.fn(), info: vi.fn() }),
  }
})

// usePanelLayout 全局单例面（dshMaximized/showDshConsole 两 ref 是本视图触点）；
// hoisted 早于 import 执行拿不到 ref——带 .value 的普通对象同形（视图只读 .value）
const layoutState = vi.hoisted(() => ({
  showDshConsole: { value: true },
  dshMaximized: { value: false },
}))
vi.mock('../../composables/usePanelLayout', () => ({
  usePanelLayout: () => layoutState,
}))

// NModal 桩（jsdom 下真实 NModal 经 teleport 挂 body 不可达；渲染函数桩，
// 运行时无模板编译器不能用 template 字符串——InstanceSessionOverview 同款）
const NModalStub = defineComponent({
  props: { show: { type: Boolean, default: false } },
  setup(props, { slots }) {
    return () => (props.show ? h('div', { class: 'modal-stub' }, [slots.default?.()]) : null)
  },
})

const FRESH_NOW = new Date('2026-12-24T12:00:00Z')

/** 微任务冲刷：api mock 即时 resolve，数跳微任务即落定（假时钟下不用 flushPromises） */
async function flush(): Promise<void> {
  for (let i = 0; i < 6; i++) await Promise.resolve()
}

const mounted: VueWrapper[] = []

function mountConsole(): VueWrapper {
  const w = mount(DshConsoleView, {
    // 桩键双写：naive-ui NModal 内部 name 是 'Modal'（VTU 按 type.name 匹配）
    global: { stubs: { NModal: NModalStub as unknown as Component, Modal: NModalStub as unknown as Component } },
  })
  mounted.push(w)
  return w
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(FRESH_NOW)
  settingsApiMock.dshToolInfo.mockResolvedValue({
    data: { url: 'http://127.0.0.1:3080/?token=t', available: true, exposeAll: true, degraded: false, tokenState: '', proxyScheme: 'http', tlsServedOnce: true },
  })
  // fetchedAt = 当前（服务端新鲜缓存形态）：新鲜窗口内的重复触发应被跳过
  settingsApiMock.dshVersions.mockResolvedValue({
    data: {
      current: '0.1.0', latest: '0.2.0', rollbackVersion: '',
      versions: [
        { version: '0.1.0', date: '2026-01-01T00:00:00Z' },
        { version: '0.2.0', date: '2026-06-01T00:00:00Z' },
      ],
      fetchedAt: Date.now(),
    },
  })
})

afterEach(() => {
  while (mounted.length) mounted.pop()?.unmount()
  vi.useRealTimers()
  vi.clearAllMocks()
})

describe('DshConsoleView 版本检查错峰（P-20261223-7）', () => {
  it('挂载时不发版本请求（只做嵌入探测与目标列表）', async () => {
    const w = mountConsole()
    await flush()
    expect(settingsApiMock.dshToolInfo).toHaveBeenCalledTimes(1)
    expect(settingsApiMock.dshTargetsList).toHaveBeenCalledTimes(1)
    expect(settingsApiMock.dshVersions).not.toHaveBeenCalled()
    // 嵌入体就绪：iframe 已渲染待 load
    expect(w.find('iframe.dsh-frame').exists()).toBe(true)
  })

  it('iframe load 触发一次版本检查；重复 load 不重复发（待查标记消费 + 新鲜窗口）', async () => {
    const w = mountConsole()
    await flush()
    expect(settingsApiMock.dshVersions).not.toHaveBeenCalled()
    await w.find('iframe.dsh-frame').trigger('load')
    await flush()
    expect(settingsApiMock.dshVersions).toHaveBeenCalledTimes(1)
    // 切换目标 / Ctrl+R 的再次 load：服务端已缓存（fetchedAt 新鲜）不再发请求
    await w.find('iframe.dsh-frame').trigger('load')
    await flush()
    expect(settingsApiMock.dshVersions).toHaveBeenCalledTimes(1)
  })

  it('iframe 未 load 时 8s 兜底触发版本检查（二者先到者，先到后不再重复）', async () => {
    const w = mountConsole()
    await flush()
    // 嵌入探测完成但 iframe 一直没 load（白屏兜底场景）
    expect(settingsApiMock.dshVersions).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(8000)
    await flush()
    expect(settingsApiMock.dshVersions).toHaveBeenCalledTimes(1)
    // 兜底消费后：同一周期再进 8s 定时器（新探测周期未开始）不重复发
    await vi.advanceTimersByTimeAsync(8000)
    await flush()
    expect(settingsApiMock.dshVersions).toHaveBeenCalledTimes(1)
  })

  it('上次响应 stale（fetchedAt 超期）：新探测周期的 load 触发补查；刷新落地后不再重复', async () => {
    const w = mountConsole()
    await flush()
    // 服务端首查即回过期缓存（7h 前探测的旧数据——stale-while-revalidate 形态）
    settingsApiMock.dshVersions.mockResolvedValue({
      data: {
        current: '0.1.0', latest: '0.2.0', rollbackVersion: '',
        versions: [{ version: '0.1.0', date: '2026-01-01T00:00:00Z' }],
        fetchedAt: Date.now() - 7 * 60 * 60 * 1000,
      },
    })
    await w.find('iframe.dsh-frame').trigger('load')
    await flush()
    expect(settingsApiMock.dshVersions).toHaveBeenCalledTimes(1)
    // 新探测周期（切换目标/Ctrl+R 同链路）置位待查 → load 触发补查（上次已 stale）
    toolbar(w).vm.$emit('refresh')
    await flush()
    settingsApiMock.dshVersions.mockResolvedValue({
      data: {
        current: '0.2.0', latest: '0.2.0', rollbackVersion: '',
        versions: [{ version: '0.2.0', date: '2026-06-01T00:00:00Z' }],
        fetchedAt: Date.now(),
      },
    })
    await w.find('iframe.dsh-frame').trigger('load')
    await flush()
    expect(settingsApiMock.dshVersions).toHaveBeenCalledTimes(2)
    expect(w.vm.versions.currentVersion.value).toBe('0.2.0')
    // 补查落地后数据新鲜：再一轮新周期 load 不再发（新鲜窗口拦截）
    toolbar(w).vm.$emit('refresh')
    await flush()
    await w.find('iframe.dsh-frame').trigger('load')
    await flush()
    expect(settingsApiMock.dshVersions).toHaveBeenCalledTimes(2)
  })
})

/** 工具栏定位（@refresh → probeAndLoad 新周期的入口） */
function toolbar(w: VueWrapper) {
  return w.findComponent({ name: 'DshConsoleToolbar' })
}
