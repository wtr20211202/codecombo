<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '../../composables/useI18n'
import { useInstanceStore } from '../../stores/instance'
import { getInstanceDisplayName } from '../../utils/instanceStatus'

/**
 * 设置弹窗实例标注（P-20261213-1 S4）：远程上下文时在弹窗头部渲染当前实例名
 * 药丸——设置分区的本机/跟随混排从静默变可解释（归属细则在悬停 title，按
 * 「只断言已核对落点」口径写死在 i18n settings.instanceBadgeTip，不得把混合
 * 分区整分区说成本机）。本机上下文零渲染零变化；自包含组件让宿主只挂一行。
 */
const { t } = useI18n()
const instanceStore = useInstanceStore()
const show = computed(() => instanceStore.isRemote)
const displayName = computed(() => getInstanceDisplayName(instanceStore.currentInstance))
</script>

<template>
  <span
    v-if="show"
    class="settings-instance-badge"
    data-testid="settings-instance-badge"
    :title="t('settings.instanceBadgeTip', { instance: displayName })"
  >{{ displayName }}</span>
</template>

<style scoped>
/* 与 AgentTerminalMini 的 .agm-remote-badge 同语言（蓝描边药丸弱样式）：
 * 只用既有设计令牌与 CSS 变量，不改 .settings-title 自身的 gap/font-weight
 *（design-tokens e2e 钉这两项计算值） */
.settings-instance-badge {
  flex-shrink: 0;
  font-size: 10px;
  line-height: 1.4;
  padding: 1px 6px;
  border-radius: 999px;
  color: var(--accent-blue);
  border: 1px solid color-mix(in srgb, var(--accent-blue) 45%, transparent);
  background: transparent;
  white-space: nowrap;
  max-width: 88px;
  overflow: hidden;
  text-overflow: ellipsis;
}
/* 窄屏（设置弹窗 390px 收口形态）头部横向空间紧——限宽省略防挤落关闭钮 */
@media (max-width: 640px) {
  .settings-instance-badge {
    max-width: 64px;
  }
}
</style>
