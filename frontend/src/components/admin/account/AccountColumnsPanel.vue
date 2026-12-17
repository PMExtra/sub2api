<template>
  <div ref="rootRef" class="relative">
    <button
      ref="triggerRef"
      type="button"
      class="btn btn-secondary px-2 md:px-3"
      :title="t('admin.accounts.viewColumns')"
      :aria-expanded="open"
      data-test="columns-panel-trigger"
      @click="toggleOpen"
    >
      <Icon name="grid" size="sm" class="md:mr-1.5" />
      <span class="hidden md:inline">{{ t('admin.accounts.viewColumns') }}</span>
      <Icon name="chevronDown" size="xs" class="ml-1 hidden md:inline" />
    </button>
    <Teleport to="body">
      <div
        v-if="open"
        ref="panelRef"
        class="fixed z-[9999] flex flex-col overflow-hidden rounded-lg border border-gray-200 bg-white shadow-xl dark:border-dark-700 dark:bg-dark-800"
        :style="panelStyle"
        data-test="columns-panel"
        @click.stop
      >
        <div class="border-b border-gray-100 px-4 py-3 dark:border-dark-700">
          <div class="mb-1.5 text-xs text-gray-400 dark:text-gray-500">{{ t('admin.accounts.columnsPanel.preview') }}</div>
          <div class="flex flex-wrap gap-1" data-test="columns-preview">
            <span
              v-for="column in preview"
              :key="column.key"
              :class="[
                'rounded px-1.5 py-0.5 text-xs',
                column.parts
                  ? 'bg-primary-50 text-primary-700 dark:bg-primary-900/30 dark:text-primary-300'
                  : 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'
              ]"
            >{{ column.label }}</span>
          </div>
        </div>

        <div class="min-h-0 flex-1 overflow-y-auto">
          <div v-if="$slots.options" class="border-b border-gray-100 px-4 py-3 dark:border-dark-700">
            <div class="mb-1 text-xs text-gray-400 dark:text-gray-500">{{ t('admin.accounts.displayOptions') }}</div>
            <slot name="options" />
          </div>

          <div class="px-2 py-2">
            <div class="mb-1 flex items-center gap-1 px-2 text-xs text-gray-400 dark:text-gray-500">
              {{ t('admin.accounts.columnsPanel.hint') }}
            </div>
            <div
              v-for="item in items"
              :key="item.key"
              :data-column-key="item.key"
              class="flex items-center gap-1 rounded-md pr-2 hover:bg-gray-50 dark:hover:bg-dark-700/60"
            >
              <button
                v-if="mergeTargets[item.key]"
                type="button"
                :data-merge-key="item.key"
                :aria-pressed="isMerged(item.key)"
                :aria-label="mergeLabel(item.key)"
                :title="mergeLabel(item.key)"
                :class="[
                  'flex h-6 w-6 shrink-0 items-center justify-center rounded transition-colors',
                  isMerged(item.key)
                    ? 'text-primary-600 hover:bg-primary-50 dark:text-primary-400 dark:hover:bg-primary-900/30'
                    : 'text-gray-400 hover:bg-gray-200 hover:text-gray-700 dark:text-gray-500 dark:hover:bg-dark-600 dark:hover:text-gray-200'
                ]"
                @click="emit('toggleMerge', item.key)"
              >
                <Icon name="cornerDownRight" size="sm" />
              </button>
              <span v-else class="w-6 shrink-0" aria-hidden="true"></span>
              <label
                :class="[
                  'flex min-w-0 flex-1 cursor-pointer items-center gap-2 py-1.5 text-sm transition-[padding]',
                  isMerged(item.key) ? 'pl-5' : '',
                  item.locked || !hiddenKeys.has(item.key)
                    ? 'text-gray-700 dark:text-gray-200'
                    : 'text-gray-400 dark:text-gray-500'
                ]"
                :data-indented="isMerged(item.key) || undefined"
              >
                <input
                  type="checkbox"
                  class="h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500 dark:border-dark-600 dark:bg-dark-800"
                  :checked="item.locked || !hiddenKeys.has(item.key)"
                  :disabled="item.locked"
                  @change="emit('toggle', item.key)"
                />
                <span class="truncate">{{ item.label }}</span>
                <span v-if="item.locked" class="ml-auto shrink-0 text-xs text-gray-400 dark:text-gray-500">
                  {{ t('admin.accounts.columnsPanel.alwaysShown') }}
                </span>
                <span v-else-if="item.note" class="ml-auto shrink-0 text-xs text-amber-600 dark:text-amber-400">
                  {{ item.note }}
                </span>
              </label>
            </div>
          </div>
        </div>

        <div class="flex items-center justify-between border-t border-gray-100 px-4 py-2.5 dark:border-dark-700">
          <span class="text-xs text-gray-500 dark:text-gray-400" data-test="columns-count">
            {{ t('admin.accounts.columnsPanel.count', { visible: visibleCount, total: items.length }) }}
          </span>
          <button
            type="button"
            class="btn btn-secondary px-2 py-1 text-xs"
            data-test="columns-reset"
            @click="emit('reset')"
          >
            {{ t('admin.accounts.columnsPanel.reset') }}
          </button>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<script lang="ts">
export interface AccountColumnsPanelItem {
  key: string
  label: string
  /** Always visible; the checkbox is shown checked and disabled. */
  locked?: boolean
  /** Short warning shown at the end of the row. */
  note?: string
}
</script>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import type { Column } from '@/components/common/types'
import { getFloatingPanelPosition } from '@/utils/floatingPanel'

const props = defineProps<{
  items: AccountColumnsPanelItem[]
  hiddenKeys: ReadonlySet<string>
  mergedKeys: ReadonlySet<string>
  /** Field each mergeable item would join (only items that can merge right now). */
  mergeTargets: Record<string, string>
  /** Resulting table columns, used for the header preview. */
  preview: Column[]
}>()

const emit = defineEmits<{
  (e: 'toggle', key: string): void
  (e: 'toggleMerge', key: string): void
  (e: 'reset'): void
  (e: 'update:open', open: boolean): void
}>()

const { t } = useI18n()

const open = ref(false)
const rootRef = ref<HTMLElement | null>(null)
const triggerRef = ref<HTMLElement | null>(null)
const panelRef = ref<HTMLElement | null>(null)
const position = reactive({ top: null as number | null, bottom: null as number | null, left: 0, width: 320, maxHeight: 480 })

const panelStyle = computed(() => ({
  top: position.top == null ? 'auto' : `${position.top}px`,
  bottom: position.bottom == null ? 'auto' : `${position.bottom}px`,
  left: `${position.left}px`,
  width: `${position.width}px`,
  maxHeight: `${position.maxHeight}px`
}))

const labelOf = (key: string) => props.items.find(item => item.key === key)?.label ?? key
const isMerged = (key: string) => !!props.mergeTargets[key] && props.mergedKeys.has(key)
const mergeLabel = (key: string) =>
  isMerged(key)
    ? t('admin.accounts.columnsPanel.unmerge')
    : t('admin.accounts.mergeColumnHint', { name: labelOf(props.mergeTargets[key]) })
const visibleCount = computed(() => props.items.filter(item => item.locked || !props.hiddenKeys.has(item.key)).length)

const updatePosition = () => {
  const trigger = triggerRef.value
  if (!trigger) return
  Object.assign(position, getFloatingPanelPosition(
    trigger.getBoundingClientRect(),
    document.documentElement.clientWidth || window.innerWidth,
    window.innerHeight,
    { maxHeightRatio: 0.8 }
  ))
}

const setOpen = (next: boolean) => {
  if (next) updatePosition()
  open.value = next
  emit('update:open', next)
}

const toggleOpen = () => setOpen(!open.value)

const handlePointerDown = (event: MouseEvent) => {
  if (!open.value) return
  const target = event.target as Node | null
  if (target && (rootRef.value?.contains(target) || panelRef.value?.contains(target))) return
  setOpen(false)
}

const handleKeydown = (event: KeyboardEvent) => {
  if (open.value && event.key === 'Escape') setOpen(false)
}

const handleReposition = () => {
  if (open.value) updatePosition()
}

onMounted(() => {
  document.addEventListener('mousedown', handlePointerDown)
  document.addEventListener('keydown', handleKeydown)
  window.addEventListener('resize', handleReposition)
  window.addEventListener('scroll', handleReposition, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', handlePointerDown)
  document.removeEventListener('keydown', handleKeydown)
  window.removeEventListener('resize', handleReposition)
  window.removeEventListener('scroll', handleReposition, true)
})

defineExpose({ close: () => setOpen(false) })
</script>
