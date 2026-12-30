<script setup lang="ts">
import { computed, ref } from 'vue'
import { NButton, NIcon, NInput, NSelect, type InputInst } from 'naive-ui'
import { CloudDownloadOutline, SearchOutline } from '@vicons/ionicons5'
import { useI18n } from '../../composables/useI18n'
import type { HomeSortMode } from '../../composables/useHomeProjects'

const searchQuery = defineModel<string>('search', { required: true })
const sortMode = defineModel<HomeSortMode>('sort', { required: true })
const props = defineProps<{
  shown: number
  total: number
  canOpen: boolean
  fetchingAll: boolean
}>()
const emit = defineEmits<{ fetchAll: []; openMatch: [] }>()
const { t } = useI18n()
const input = ref<InputInst | null>(null)
const sortOptions = computed(() => [
  { label: t('home.sortRecent'), value: 'recent' },
  { label: t('home.sortName'), value: 'name' },
  { label: t('home.sortBranch'), value: 'branch' },
])

function clearSearch() {
  searchQuery.value = ''
  input.value?.focus()
}

function onSearchKey(event: KeyboardEvent) {
  if (event.isComposing || event.repeat || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return
  if (event.key === 'Escape' && searchQuery.value) {
    event.stopPropagation()
    clearSearch()
  } else if (event.key === 'Enter' && props.canOpen) {
    event.preventDefault()
    emit('openMatch')
  }
}

defineExpose({ clearSearch })
</script>

<template>
  <div class="home-toolbar">
    <h1 class="toolbar-title">
      {{ t('home.projects') }}
      <span
        class="toolbar-count"
        role="status"
      >{{ searchQuery.trim() ? shown + ' / ' + total : total }}</span>
    </h1>
    <div class="toolbar-search">
      <n-input
        ref="input"
        v-model:value="searchQuery"
        :input-props="{ 'aria-label': t('home.searchHint'), enterkeyhint: 'search' }"
        :placeholder="t('home.searchPlaceholder')"
        :title="t('home.searchHint')"
        class="toolbar-search-input"
        clearable
        @keydown="onSearchKey"
        @clear="clearSearch"
      >
        <template #prefix>
          <n-icon
            size="16"
            data-icon-action="common.search"
          >
            <SearchOutline />
          </n-icon>
        </template>
        <template #suffix>
          <kbd v-if="canOpen">{{ t('home.openMatch') }}</kbd>
        </template>
      </n-input>
    </div>
    <n-select
      v-model:value="sortMode"
      :options="sortOptions"
      :aria-label="t('home.sortBy')"
      class="toolbar-sort"
    />
    <n-button
      class="toolbar-fetch-all"
      :loading="fetchingAll"
      :title="t('git.fetchAll.hint')"
      @click="emit('fetchAll')"
    >
      <template #icon>
        <n-icon data-icon-action="git.fetch">
          <CloudDownloadOutline />
        </n-icon>
      </template>
      {{ t('git.fetchAll.button') }}
    </n-button>
  </div>
</template>

<style scoped>
.home-toolbar {
  display: grid;
  grid-template-columns: 1fr minmax(200px, 360px) 168px auto;
  gap: var(--space-3);
  align-items: center;
  margin-bottom: 24px;
}
.toolbar-title {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  font: var(--fw-semibold) 24px/1.4 var(--font-ui);
  color: var(--text-primary);
}
.toolbar-count {
  padding: 2px var(--space-2);
  font: var(--fw-medium) 12px/1.5 var(--font-mono);
  color: var(--text-body);
  border: 1px solid var(--border-default);
  background: var(--bg-elevated);
  border-radius: 999px;
  white-space: nowrap;
}
.toolbar-search, .toolbar-sort { min-width: 0; }
.toolbar-search :deep(.n-icon) { color: var(--text-muted); }
.toolbar-search kbd {
  padding: 1px var(--space-1);
  font: 11px/1.5 var(--font-ui);
  color: var(--text-secondary);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-sm);
  white-space: nowrap;
}
@media (max-width: 900px) {
  .home-toolbar {
    grid-template-columns: 1fr minmax(0, 168px) auto;
    gap: var(--space-2);
    margin-bottom: var(--space-4);
  }
  .toolbar-search { grid-column: 1 / -1; grid-row: 2; }
  .toolbar-title { font-size: 20px; }
}
@media (max-width: 520px) {
  .home-toolbar { grid-template-columns: minmax(0, 1fr) auto; }
  .toolbar-title { grid-column: 1 / -1; }
}
@media (pointer: coarse) {
  .toolbar-search-input :deep(input) { font-size: 16px; }
}
</style>
