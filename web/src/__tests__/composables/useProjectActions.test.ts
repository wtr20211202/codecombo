import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest'
import type { Mock } from 'vitest'
import { useProjectActions } from '@/composables/useProjectActions'
import { useProjectStore } from '@/stores/project'
import { settingsApi } from '@/api/client'
import { createPinia, setActivePinia } from 'pinia'
import { withSetup } from '../mocks/withSetup'

// naive-ui 一站式工厂：withSetup 挂真 setup 上下文时 usePushPrToast 的
// useMessage() 需要 mock（真 provider 在 jsdom 不存在，自愈用例组挂组件）
vi.mock('naive-ui', async (importOriginal) =>
  (await import('@/__tests__/mocks/naiveRuntime')).mockNaiveUi(await importOriginal()),
)

// settingsApi 部分模拟（其余导出保持真实实现——同文件既有用例与 store 链依赖它们，
// 真实模块底层 axios 已由 setup.ts 全局模拟）。fetchBuildInfo 失败/成功路径需可控
vi.mock('@/api/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/client')>()
  return {
    ...actual,
    settingsApi: {
      ...actual.settingsApi,
      get: vi.fn(),
    },
  }
})

const getMock = settingsApi.get as unknown as Mock

describe('useProjectActions', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  describe('parsePathSegments', () => {
    it('解析路径为 parent 和 prefix', () => {
      const { parsePathSegments } = useProjectActions(() => [])
      const result = parsePathSegments('/home/user/project')
      expect(result).toEqual({ parent: '/home/user', prefix: 'project' })
    })

    it('处理 Windows 反斜杠路径', () => {
      const { parsePathSegments } = useProjectActions(() => [])
      const result = parsePathSegments('C:\\Users\\test')
      expect(result).toEqual({ parent: 'C:/Users', prefix: 'test' })
    })

    it('空字符串或极短输入返回 null', () => {
      const { parsePathSegments } = useProjectActions(() => [])
      expect(parsePathSegments('')).toBeNull()
      expect(parsePathSegments('a')).toBeNull()
    })

    it('无分隔符的路径返回 null', () => {
      const { parsePathSegments } = useProjectActions(() => [])
      expect(parsePathSegments('home')).toBeNull()
    })
  })

  describe('handleAddProject', () => {
    it('空路径返回 false 并显示警告', async () => {
      const { handleAddProject } = useProjectActions(() => [])
      const result = await handleAddProject()
      expect(result).toBe(false)
    })

    it('无项目名时从路径推断', async () => {
      const projectStore = useProjectStore()
      const addSpy = vi.spyOn(projectStore, 'addProject').mockResolvedValue()

      const { handleAddProject, newProjectPath } = useProjectActions(() => [])
      newProjectPath.value = '/home/user/my-project'

      const result = await handleAddProject()
      expect(result).toBe(true)
      expect(addSpy).toHaveBeenCalledWith('my-project', '/home/user/my-project')
    })

    it('addProject 失败时返回 false', async () => {
      const projectStore = useProjectStore()
      vi.spyOn(projectStore, 'addProject').mockRejectedValue(new Error('fail'))

      const { handleAddProject, newProjectPath, newProjectName } = useProjectActions(() => [])
      newProjectPath.value = '/test'
      newProjectName.value = 'test'

      const result = await handleAddProject()
      expect(result).toBe(false)
    })
  })

  describe('openFilesRef 可选', () => {
    it('不传 openFilesRef 时正常构造', () => {
      const actions = useProjectActions()
      expect(actions.showAddModal).toBeDefined()
      expect(actions.showSettingsModal).toBeDefined()
      expect(actions.aheadBehindMap).toBeDefined()
    })
  })

  // 版本信息自愈（P-20261208-2）：挂载期静默拉取失败的退避重试 / 可见与 online
  // 再触发 / 成功即止 / 卸载清理 + disposed 防回写 / in-flight 去重
  describe('fetchBuildInfo 自愈', () => {
    beforeEach(() => {
      vi.useFakeTimers()
      getMock.mockReset()
    })
    afterEach(() => {
      vi.useRealTimers()
      // visibilityState 门控测试的 jsdom 属性覆盖还原
      Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    })

    /** 建实例（withSetup 挂真 setup 上下文，onScopeDispose 可经 app.unmount 触发） */
    function buildSelf() {
      const { result, app } = withSetup(() => useProjectActions())
      return { actions: result, app }
    }

    function setVisibility(state: 'visible' | 'hidden'): void {
      Object.defineProperty(document, 'visibilityState', { value: state, configurable: true })
    }

    function dispatchVisible(): void {
      document.dispatchEvent(new Event('visibilitychange'))
    }

    function dispatchOnline(): void {
      window.dispatchEvent(new Event('online'))
    }

    it('失败后按 3s/10s 指数退避重试，第 3 次成功即止不再排程', async () => {
      getMock.mockRejectedValueOnce(new Error('boom1'))
      getMock.mockRejectedValueOnce(new Error('boom2'))
      getMock.mockResolvedValueOnce({ data: { version: '1.2.3', commit: 'abc', buildTime: 't', goVersion: 'go', platform: 'p' } })

      const { actions, app } = buildSelf()
      try {
        void actions.fetchBuildInfo()
        await vi.advanceTimersByTimeAsync(0) // 首败落地 + 排程 3s
        expect(getMock).toHaveBeenCalledTimes(1)
        expect(actions.buildInfo.value).toBeNull()

        await vi.advanceTimersByTimeAsync(3000) // 第 1 次重试
        expect(getMock).toHaveBeenCalledTimes(2)

        await vi.advanceTimersByTimeAsync(10000) // 第 2 次重试（成功）
        expect(getMock).toHaveBeenCalledTimes(3)
        expect(actions.buildInfo.value?.version).toBe('1.2.3')

        await vi.advanceTimersByTimeAsync(60000) // 成功即止：不再有任何排程
        expect(getMock).toHaveBeenCalledTimes(3)
      } finally {
        app.unmount()
      }
    })

    it('退避耗尽仍失败不再排程，等唤醒事件或占位点击再触发', async () => {
      getMock.mockRejectedValue(new Error('down'))

      const { actions, app } = buildSelf()
      try {
        void actions.fetchBuildInfo()
        await vi.advanceTimersByTimeAsync(0)
        await vi.advanceTimersByTimeAsync(3000) // 退避 1
        await vi.advanceTimersByTimeAsync(10000) // 退避 2
        expect(getMock).toHaveBeenCalledTimes(3)
        expect(actions.buildInfo.value).toBeNull()

        await vi.advanceTimersByTimeAsync(30000) // 耗尽后不再自动排程
        expect(getMock).toHaveBeenCalledTimes(3)

        // 手动恢复出口（状态栏占位点击同一入口）：立即重试
        void actions.fetchBuildInfo()
        await vi.advanceTimersByTimeAsync(0)
        expect(getMock).toHaveBeenCalledTimes(4)
      } finally {
        app.unmount()
      }
    })

    it('visibilitychange→visible 与 online 再触发，hidden 不动作，触发取消挂起退避', async () => {
      getMock.mockRejectedValue(new Error('down'))

      const { actions, app } = buildSelf()
      try {
        void actions.fetchBuildInfo()
        await vi.advanceTimersByTimeAsync(0) // 首败，3s 退避挂起 + 唤醒监听在挂
        expect(getMock).toHaveBeenCalledTimes(1)

        setVisibility('hidden')
        dispatchVisible()
        await vi.advanceTimersByTimeAsync(0)
        expect(getMock).toHaveBeenCalledTimes(1) // hidden 派发不动作（唤醒语义=回到可见）

        setVisibility('visible')
        dispatchVisible()
        await vi.advanceTimersByTimeAsync(0)
        expect(getMock).toHaveBeenCalledTimes(2) // visible 立即重试

        // 原 3s 退避已被触发入口取消（下一退避是 10s）——3s 点上无请求
        await vi.advanceTimersByTimeAsync(3000)
        expect(getMock).toHaveBeenCalledTimes(2)
        await vi.advanceTimersByTimeAsync(7000) // 10s 退避到期
        expect(getMock).toHaveBeenCalledTimes(3)

        dispatchOnline()
        await vi.advanceTimersByTimeAsync(0)
        expect(getMock).toHaveBeenCalledTimes(4) // online 直接触发
      } finally {
        app.unmount()
      }
    })

    it('成功即止卸唤醒监听：可见/online 不再触发请求', async () => {
      getMock.mockRejectedValueOnce(new Error('boom'))
      getMock.mockResolvedValueOnce({ data: { version: '9.9.9' } })

      const { actions, app } = buildSelf()
      try {
        void actions.fetchBuildInfo()
        await vi.advanceTimersByTimeAsync(0) // 首败
        await vi.advanceTimersByTimeAsync(3000) // 重试成功
        expect(actions.buildInfo.value?.version).toBe('9.9.9')
        expect(getMock).toHaveBeenCalledTimes(2)

        dispatchVisible()
        dispatchOnline()
        await vi.advanceTimersByTimeAsync(30000)
        expect(getMock).toHaveBeenCalledTimes(2) // 唤醒监听已卸，零触发
      } finally {
        app.unmount()
      }
    })

    it('in-flight 去重：退避定时器与事件触发并发时合并为一次在途请求', async () => {
      let resolveGet!: (v: unknown) => void
      getMock.mockImplementationOnce(() => new Promise((r) => { resolveGet = r }))

      const { actions, app } = buildSelf()
      try {
        void actions.fetchBuildInfo() // 在途（挂起 promise）
        void actions.fetchBuildInfo() // 并发第二枪 → 去重合并
        await vi.advanceTimersByTimeAsync(0)
        expect(getMock).toHaveBeenCalledTimes(1)

        resolveGet({ data: { version: '2.0.0' } })
        await vi.advanceTimersByTimeAsync(0)
        expect(actions.buildInfo.value?.version).toBe('2.0.0')
        expect(getMock).toHaveBeenCalledTimes(1)
      } finally {
        app.unmount()
      }
    })

    it('卸载清理：挂起退避定时器不触发、唤醒监听摘除', async () => {
      getMock.mockRejectedValue(new Error('down'))

      const { actions, app } = buildSelf()
      void actions.fetchBuildInfo()
      await vi.advanceTimersByTimeAsync(0) // 首败，3s 退避挂起
      app.unmount()

      await vi.advanceTimersByTimeAsync(30000)
      expect(getMock).toHaveBeenCalledTimes(1) // 定时器已清，无重试
      dispatchVisible()
      dispatchOnline()
      await vi.advanceTimersByTimeAsync(0)
      expect(getMock).toHaveBeenCalledTimes(1) // 唤醒监听已摘
    })

    it('disposed 防回写：卸载时在途请求落地不写 buildInfo', async () => {
      let resolveGet!: (v: unknown) => void
      getMock.mockImplementationOnce(() => new Promise((r) => { resolveGet = r }))

      const { actions, app } = buildSelf()
      void actions.fetchBuildInfo() // 在途
      app.unmount() // 卸载时请求仍未返回

      resolveGet({ data: { version: '3.0.0' } })
      await vi.advanceTimersByTimeAsync(0)
      expect(actions.buildInfo.value).toBeNull() // disposed 标记拦住回写

      void actions.fetchBuildInfo() // 卸载后不再发起新请求
      await vi.advanceTimersByTimeAsync(0)
      expect(getMock).toHaveBeenCalledTimes(1)
    })
  })

  // 注：formatBytes 用例随 P-20261109-2 死代码清除移除——更新检查/UI 已收敛在
  // VersionPanel.vue，composable 侧不再导出 formatBytes
})
