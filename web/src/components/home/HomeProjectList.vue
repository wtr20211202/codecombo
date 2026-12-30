<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { NButton, NIcon, NSkeleton } from 'naive-ui'
import {
  AddOutline, DuplicateOutline, FolderOpenOutline, HelpCircleOutline, TimeOutline,
  SearchOutline, WarningOutline, SnowOutline, ChevronDownOutline, ChevronForwardOutline,
} from '@vicons/ionicons5'
import { useI18n } from '../../composables/useI18n'
import type { HomeProjectGroup, HomeSortMode } from '../../composables/useHomeProjects'
import type { Project } from '../../stores/project'
import type { AheadBehind } from '../../utils/aheadBehind'
import HomeProjectCard from './HomeProjectCard.vue'
import HomeToolbar from './HomeToolbar.vue'

const { t } = useI18n()
const search = defineModel<string>('search', { required: true })
const sort = defineModel<HomeSortMode>('sort', { required: true })
const props = defineProps<{
  groups: HomeProjectGroup[]
  total: number
  shown: number
  loading: boolean
  failed: boolean
  fetchingAll: boolean
  aheadBehind: Record<string, AheadBehind>
}>()
const emit = defineEmits<{
  add: []
  clone: []
  help: []
  retry: []
  fetchAll: []
  enter: [id: string]
  remove: [project: Project]
  relocate: [project: Project]
  context: [project: Project, event: MouseEvent]
}>()

const toolbar = ref<InstanceType<typeof HomeToolbar> | null>(null)
const onlyMatch = computed(() => {
  if (!search.value.trim() || props.shown !== 1) return
  const project = props.groups[0]?.items[0]
  if (project?.frozen && !frozenExpanded.value) return
  return project?.valid !== false ? project : undefined
})

// 搜索时自动展开命中的冻结项目，手动折叠仅作用于本次搜索。
const frozenOpen = ref(false)
const searching = computed(() => !!search.value.trim())
const searchExpanded = ref(true)
watch(search, () => { searchExpanded.value = true })
const frozenExpanded = computed({
  get: () => searching.value ? searchExpanded.value : frozenOpen.value,
  set: value => {
    if (searching.value) searchExpanded.value = value
    else frozenOpen.value = value
  },
})

function openMatch() {
  if (onlyMatch.value) emit('enter', onlyMatch.value.id)
}
</script>

<template>
  <div class="project-list">
    <div
      v-if="loading"
      class="home-grid home-skeleton"
      aria-busy="true"
    >
      <div
        v-for="i in 4"
        :key="i"
        class="home-skeleton-card"
      >
        <n-skeleton
          width="55%"
          height="20px"
        />
        <n-skeleton
          width="75%"
          height="14px"
        />
        <n-skeleton
          width="40%"
          height="16px"
        />
      </div>
    </div>

    <div
      v-else-if="!total"
      class="home-empty"
    >
      <div class="empty-icon">
        <n-icon size="38">
          <WarningOutline v-if="failed" />
          <FolderOpenOutline v-else />
        </n-icon>
      </div>
      <h1>{{ failed ? t('home.loadFailed') : t('home.noProjects') }}</h1>
      <n-button
        v-if="failed"
        type="primary"
        @click="emit('retry')"
      >
        {{ t('common.retry') }}
      </n-button>
      <template v-else>
        <p>{{ t('home.empty.tagline') }}</p>
        <div class="home-empty-extra">
          <n-button
            type="primary"
            @click="emit('add')"
          >
            <template #icon>
              <n-icon data-icon-action="common.new">
                <AddOutline />
              </n-icon>
            </template>
            {{ t('home.addFirst') }}
          </n-button>
          <n-button @click="emit('clone')">
            <template #icon>
              <n-icon data-icon-action="git.clone">
                <DuplicateOutline />
              </n-icon>
            </template>
            {{ t('home.empty.cloneFromUrl') }}
          </n-button>
        </div>
        <n-button
          text
          type="primary"
          @click="emit('help')"
        >
          <template #icon>
            <n-icon><HelpCircleOutline /></n-icon>
          </template>
          {{ t('home.empty.quickStart') }}
        </n-button>
      </template>
    </div>

    <template v-else>
      <HomeToolbar
        ref="toolbar"
        v-model:search="search"
        v-model:sort="sort"
        :shown="shown"
        :total="total"
        :can-open="!!onlyMatch"
        :fetching-all="fetchingAll"
        @fetch-all="emit('fetchAll')"
        @open-match="openMatch"
      />

      <section
        v-for="group in groups"
        :key="group.kind"
        class="project-section"
        :class="{ 'frozen-section': group.kind === 'frozen' }"
      >
        <button
          v-if="group.kind === 'frozen'"
          class="section-label frozen-toggle"
          type="button"
          :aria-expanded="frozenExpanded"
          @click="frozenExpanded = !frozenExpanded"
        >
          <n-icon size="16">
            <SnowOutline />
          </n-icon>
          {{ t('project.frozen.sectionLabel') }}
          <span class="frozen-count">{{ group.items.length }}</span>
          <n-icon size="14">
            <ChevronDownOutline v-if="frozenExpanded" />
            <ChevronForwardOutline v-else />
          </n-icon>
        </button>
        <h2
          v-else-if="group.kind === 'recent' || groups[0]?.kind === 'recent'"
          class="section-label"
        >
          <n-icon size="16">
            <TimeOutline v-if="group.kind === 'recent'" />
            <FolderOpenOutline v-else />
          </n-icon>
          {{ group.kind === 'recent' ? t('home.sortRecent') : t('home.otherProjects') }}
          <span class="section-count">{{ group.items.length }}</span>
        </h2>
        <div
          v-if="group.kind !== 'frozen' || frozenExpanded"
          class="home-grid"
          :class="{ 'small-grid': total <= 2 }"
        >
          <HomeProjectCard
            v-for="project in group.items"
            :key="project.id"
            :project="project"
            :is-recent="group.kind === 'recent'"
            :ahead="aheadBehind[project.id]?.ahead ?? 0"
            :behind="aheadBehind[project.id]?.behind ?? 0"
            @enter="emit('enter', project.id)"
            @remove="emit('remove', project)"
            @relocate="emit('relocate', project)"
            @context="emit('context', project, $event)"
          />
          <div
            v-if="total === 1 && !searching"
            class="project-links"
          >
            <button
              type="button"
              @click="emit('add')"
            >
              <n-icon data-icon-action="common.new">
                <AddOutline />
              </n-icon>
              {{ t('home.addLocal') }}
            </button>
            <button
              type="button"
              @click="emit('clone')"
            >
              <n-icon data-icon-action="git.clone">
                <DuplicateOutline />
              </n-icon>
              {{ t('home.empty.cloneFromUrl') }}
            </button>
            <button
              type="button"
              @click="emit('help')"
            >
              <n-icon><HelpCircleOutline /></n-icon>
              {{ t('home.empty.quickStart') }}
            </button>
          </div>
        </div>
      </section>
      <div
        v-if="!shown"
        class="home-empty search-empty"
        role="status"
      >
        <n-icon size="32">
          <SearchOutline />
        </n-icon>
        <h2>{{ t('home.noMatches') }}</h2>
        <p>{{ t('home.searchHint') }}</p>
        <n-button @click="toolbar?.clearSearch()">
          {{ t('home.clearSearch') }}
        </n-button>
      </div>
    </template>
  </div>
</template>

<style scoped>
.project-list {
  max-width: var(--home-width);
  margin-inline: auto;
  padding: clamp(var(--space-4), 3vw, 36px) var(--home-inset) 40px;
}
.project-section + .project-section { margin-top: 28px; }
.section-label {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--text-body);
  margin-bottom: var(--space-3);
  font: var(--fw-semibold) 14px/1.5 var(--font-ui);
}
.section-count, .frozen-count {
  color: var(--text-muted);
  font: var(--fw-medium) 12px var(--font-mono);
}
.frozen-toggle {
  min-height: 36px;
  width: 100%;
  background: none;
  border: 0;
  border-top: 1px solid var(--border-default);
  padding-top: var(--space-3);
  color: var(--text-secondary);
  cursor: pointer;
}
.frozen-toggle:hover { color: var(--brand-accent); }
.home-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 310px), 1fr));
  gap: var(--space-4);
}
.small-grid {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
.project-links {
  display: grid;
  gap: var(--space-2);
}
.project-links button {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-md);
  color: var(--text-body);
  background: var(--bg-elevated);
  font: var(--fw-medium) 14px var(--font-ui);
  cursor: pointer;
  transition: background-color var(--motion-fast), border-color var(--motion-fast);
}
.project-links .n-icon { color: var(--brand-accent); font-size: 18px; }
.project-links button:is(:hover, :focus-visible) {
  border-color: var(--brand-accent);
  background: var(--brand-accent-soft);
}
@media (max-width: 700px) {
  .small-grid { grid-template-columns: minmax(0, 1fr); }
}
.home-skeleton-card {
  display: grid;
  gap: var(--space-4);
  padding: var(--space-4);
  min-height: 144px;
  background: var(--bg-elevated);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-lg);
}
.home-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  min-height: 60vh;
  text-align: center;
  color: var(--text-secondary);
}
.empty-icon {
  display: grid;
  place-items: center;
  width: 76px;
  height: 76px;
  margin-bottom: var(--space-2);
  border-radius: 50%;
  color: var(--brand-accent);
  background: var(--brand-gradient-soft);
}
.home-empty h1, .home-empty h2 {
  font: var(--fw-semibold) 22px/1.4 var(--font-ui);
  color: var(--text-primary);
}
.home-empty p { max-width: 40ch; line-height: 1.75; }
.home-empty-extra {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: var(--space-3);
  margin-block: var(--space-3);
}
.search-empty { min-height: 40vh; }
.search-empty h2 { font-size: 18px; }
@media (max-width: 520px) {
  .home-grid { gap: var(--space-3); }
  .project-section + .project-section { margin-top: 20px; }
  .home-empty-extra { flex-direction: column; }
}
</style>
