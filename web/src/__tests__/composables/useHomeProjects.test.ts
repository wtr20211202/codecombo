import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { useProjectStore, type Project } from '@/stores/project'
import { safeStorage } from '@/utils/storage'
import { useHomeProjects } from '@/composables/useHomeProjects'

vi.mock('naive-ui', async (importOriginal) =>
  (await import('@/__tests__/mocks/naiveRuntime')).mockNaiveUi(await importOriginal()))
vi.mock('vue-i18n', async (importOriginal) =>
  (await import('@/__tests__/mocks/naiveRuntime')).mockVueI18n(await importOriginal()))

function project(name: string, currentBranch: string, frozen = false): Project {
  return { id: name, name, path: '/workspace/' + name, currentBranch, valid: true, remoteURL: '', frozen }
}

describe('useHomeProjects', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    useProjectStore().projects = [project('docs', 'alpha'), project('api', 'main'), project('archive', 'beta', true)]
  })
  afterEach(() => {
    safeStorage.removeItem('home-recent-projects')
    safeStorage.removeItem('home-sort-mode')
    vi.restoreAllMocks()
  })

  it('最近打开按访问顺序展示，冻结项目不重复进入最近分组', () => {
    const home = useHomeProjects()
    home.rememberOpened('docs')
    home.rememberOpened('archive')
    home.rememberOpened('api')
    home.rememberOpened('docs')
    expect(home.groupedProjects.value.map(g => [g.kind, g.items.map(p => p.id)])).toEqual([
      ['recent', ['docs', 'api']], ['frozen', ['archive']],
    ])
    expect(useProjectStore().projects.map(p => p.id)).toEqual(['docs', 'api', 'archive'])
  })

  it('分支排序后按路径或分支过滤，连续搜索不重排，清空即恢复', async () => {
    const home = useHomeProjects()
    home.sortMode.value = 'branch'
    expect(home.filteredProjects.value.map(p => p.id)).toEqual(['docs', 'archive', 'api'])
    const compare = vi.spyOn(String.prototype, 'localeCompare')
    home.searchQuery.value = ' /WORKSPACE/ '
    const all = home.filteredProjects.value
    home.searchQuery.value = 'BEta'
    const frozen = home.groupedProjects.value
    home.searchQuery.value = 'no-result'
    const empty = home.groupedProjects.value
    home.searchQuery.value = ''
    const restored = home.filteredProjects.value
    expect(compare).not.toHaveBeenCalled()
    compare.mockRestore()
    expect(all).toEqual(restored)
    expect(frozen).toEqual([{ kind: 'frozen', items: [project('archive', 'beta', true)] }])
    expect(empty).toEqual([])
    expect(home.groupedProjects.value.map(g => g.kind)).toEqual(['others', 'frozen'])
    await nextTick()
    expect(safeStorage.getItem('home-sort-mode')).toBe('branch')
  })

  it('损坏的偏好不阻断首屏，项目变更后更新排序', () => {
    safeStorage.setItem('home-recent-projects', '{}')
    safeStorage.setItem('home-sort-mode', 'unknown')
    const home = useHomeProjects()
    expect(home.sortMode.value).toBe('recent')
    expect(home.groupedProjects.value[0]?.items.map(p => p.id)).toEqual(['api', 'docs'])
    useProjectStore().projects.push(project('blog', 'main'))
    expect(home.groupedProjects.value[0]?.items.map(p => p.id)).toEqual(['api', 'blog', 'docs'])
  })
})
