<script setup lang="ts">
import { computed } from 'vue'
import { NIcon } from 'naive-ui'
import {
  ArrowDownOutline, ArrowUpOutline, EllipsisHorizontalOutline, GitBranchOutline,
  LockClosedOutline, TrashOutline,
} from '@vicons/ionicons5'
import { useI18n } from '../../composables/useI18n'
import type { Project } from '../../stores/project'

const props = defineProps<{
  project: Project
  ahead: number
  behind: number
  isRecent?: boolean
}>()
const emit = defineEmits<{
  enter: []
  remove: []
  relocate: []
  context: [ev: MouseEvent]
}>()
const { t } = useI18n()

// 名称首字符与主题色配对，重排、搜索和分组时保持一致。
const initial = computed(() => Array.from(props.project.name.trim())[0]?.toUpperCase() || '·')
const tones = ['var(--brand-accent)', 'var(--accent-purple)', 'var(--accent-green)', 'var(--accent-orange)']
const tone = computed(() => tones[(initial.value.codePointAt(0) ?? 0) % tones.length])
</script>

<template>
  <article
    class="project-card"
    :class="{
      'project-card-invalid': project.valid === false,
      'is-recent': isRecent,
      'project-card-frozen': project.frozen,
    }"
    @click="emit('enter')"
    @contextmenu.prevent="emit('context', $event)"
  >
    <div class="project-card-header">
      <span
        class="project-initial"
        :style="{ '--tone': tone }"
        aria-hidden="true"
      >{{ initial }}</span>
      <button
        type="button"
        class="project-name"
        :title="project.name"
        @click.stop="emit('enter')"
      >
        {{ project.name }}
      </button>
      <span
        v-if="project.valid === false"
        class="project-invalid-badge"
      >
        {{ t('home.invalidPath') }}
      </span>
      <span
        v-else-if="project.gitRepo === false"
        class="project-nongit-badge"
      >
        {{ t('home.notGitBadge') }}
      </span>
      <n-icon
        v-if="project.locked"
        size="15"
        class="project-locked-badge"
        :title="t('project.locked.badgeTitle')"
        :aria-label="t('project.locked.badgeTitle')"
      >
        <LockClosedOutline />
      </n-icon>
      <button
        type="button"
        class="card-action project-remove-btn"
        :title="t('home.removeTitle')"
        :aria-label="t('home.removeTitle')"
        @click.stop="emit('remove')"
      >
        <n-icon
          size="16"
          data-icon-action="common.delete"
        >
          <TrashOutline />
        </n-icon>
      </button>
      <button
        type="button"
        class="card-action project-menu-btn"
        :title="t('layout.moreActions')"
        :aria-label="t('home.projectOptions', { name: project.name })"
        aria-haspopup="menu"
        @click.stop="emit('context', $event)"
      >
        <n-icon
          size="18"
          data-icon-action="common.more"
        >
          <EllipsisHorizontalOutline />
        </n-icon>
      </button>
    </div>
    <div
      class="project-path"
      :title="project.path"
    >
      {{ project.path }}
    </div>

    <div
      v-if="project.valid === false"
      class="project-invalid-hint project-invalid-actions"
    >
      <span>{{ t('home.invalidHint') }}</span>
      <button
        type="button"
        class="invalid-relocate-btn"
        @click.stop="emit('relocate')"
      >
        {{ t('home.relocate') }}
      </button>
    </div>
    <div
      v-else-if="project.gitRepo === false"
      class="project-invalid-hint project-nongit-hint"
    >
      {{ t('home.notGitHint') }}
    </div>
    <template v-else>
      <div
        v-if="project.remoteURL"
        class="project-remote"
        :title="project.remoteURL"
      >
        {{ project.remoteURL }}
      </div>
      <div class="project-branch">
        <n-icon
          size="15"
          class="branch-icon"
        >
          <GitBranchOutline />
        </n-icon>
        <span
          class="branch-name"
          :title="project.currentBranch || t('home.noBranch')"
        >{{ project.currentBranch || t('home.noBranch') }}</span>
        <span
          v-if="ahead > 0"
          class="badge-ahead"
          :title="t('home.ahead', { count: ahead })"
        >
          <n-icon size="13"><ArrowUpOutline /></n-icon>{{ ahead }}
        </span>
        <span
          v-if="behind > 0"
          class="badge-behind"
          :title="t('home.behind', { count: behind })"
        >
          <n-icon size="13"><ArrowDownOutline /></n-icon>{{ behind }}
        </span>
      </div>
    </template>
  </article>
</template>

<style scoped>
.project-card {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-4) var(--space-4) var(--space-3);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-lg);
  background: var(--bg-elevated);
  cursor: pointer;
  transition: border-color var(--motion-base), box-shadow var(--motion-base);
}
.project-card.is-recent {
  background: linear-gradient(125deg, color-mix(in srgb, var(--brand-accent) 5%, transparent), transparent 60%), var(--bg-elevated);
  border-color: color-mix(in srgb, var(--brand-accent) 30%, var(--border-default));
}
.project-card-frozen { border-style: dashed; background: var(--bg-panel); }
.project-card:is(:hover, :focus-within) {
  border-color: var(--brand-accent);
  box-shadow: var(--shadow-soft);
}
.project-card-header {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-bottom: var(--space-2);
}
.project-initial {
  display: grid;
  place-items: center;
  flex: 0 0 34px;
  height: 34px;
  color: color-mix(in srgb, var(--tone) 80%, var(--text-primary));
  background: color-mix(in srgb, var(--tone) 12%, transparent);
  border-radius: var(--radius-md);
  font: var(--fw-semibold) 17px var(--font-display);
}
.project-name, .project-path, .project-remote, .branch-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.project-name {
  flex: 1;
  padding: 0;
  background: none;
  border: 0;
  cursor: pointer;
  text-align: left;
  font: var(--fw-semibold) 16px/1.6 var(--font-display);
  color: var(--text-primary);
  letter-spacing: -0.2px;
}
.card-action {
  display: grid;
  place-items: center;
  flex: 0 0 32px;
  height: 32px;
  border-radius: var(--radius-md);
  border: 0;
  cursor: pointer;
  color: var(--text-secondary);
  background: none;
  transition: background-color var(--motion-fast), color var(--motion-fast);
}
.card-action:is(:hover, :focus-visible) {
  color: var(--brand-accent);
  background: var(--brand-accent-soft);
}
.project-menu-btn { margin-left: -4px; }
.project-remove-btn:is(:hover, :focus-visible) {
  color: var(--accent-red);
  background: color-mix(in srgb, var(--accent-red) 10%, transparent);
}
.project-remove-btn { color: var(--text-muted); }
@media (pointer: coarse) {
  .card-action { flex-basis: var(--hit-target-min); height: var(--hit-target-min); }
}
.project-path, .project-remote {
  font: 12px/1.5 var(--font-mono);
  color: var(--text-secondary);
}
.project-path { color: var(--text-body); }
.project-remote { margin-bottom: var(--space-2); }
.project-path:not(:has(+ .project-remote)) { margin-bottom: var(--space-2); }
.project-branch {
  display: flex;
  align-items: center;
  gap: 6px;
  padding-top: 10px;
  margin-top: auto;
  border-top: 1px solid var(--border-subtle);
  font: var(--fw-medium) 12px/20px var(--font-mono);
  color: var(--text-body);
}
.branch-name { margin-right: auto; }
.branch-icon { color: var(--brand-accent); }
.badge-ahead, .badge-behind {
  display: inline-flex;
  align-items: center;
  padding: 0 6px;
  border-radius: 999px;
  color: var(--accent-green);
  background: color-mix(in srgb, currentColor 12%, transparent);
}
.badge-behind { color: var(--accent-orange); }
.project-nongit-badge, .project-invalid-badge {
  flex: none;
  padding: 2px 6px;
  font-size: 11px;
  color: var(--text-secondary);
  background: color-mix(in srgb, currentColor 10%, transparent);
  border-radius: var(--radius-sm);
}
.project-locked-badge { color: var(--accent-orange); }
.project-invalid-badge { color: var(--accent-red); }
.project-invalid-hint {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: auto;
  font-size: 12px;
  line-height: 1.5;
  color: var(--text-secondary);
}
.project-invalid-actions { color: var(--accent-red); }
.invalid-relocate-btn {
  padding: 6px var(--space-2);
  flex: none;
  font: inherit;
  color: var(--brand-accent);
  background: var(--brand-accent-soft);
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.invalid-relocate-btn:hover { text-decoration: underline; }
</style>
