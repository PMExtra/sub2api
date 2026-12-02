<template>
  <div
    class="group/priority inline-flex h-7 items-center rounded-lg border transition-colors duration-150"
    :class="[
      editing || dirty
        ? 'border-primary-300 bg-primary-50/70 dark:border-primary-700 dark:bg-primary-900/20'
        : 'border-transparent hover:border-gray-200 hover:bg-gray-50 dark:hover:border-dark-600 dark:hover:bg-dark-700/60'
    ]"
    :data-testid="testId + '-cell'"
  >
    <button
      type="button"
      class="flex h-full w-6 items-center justify-center rounded-l-lg text-gray-500 opacity-0 transition hover:bg-gray-200/70 hover:text-primary-600 focus:opacity-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 disabled:cursor-not-allowed disabled:text-gray-300 disabled:hover:bg-transparent disabled:hover:text-gray-300 dark:disabled:text-dark-600 dark:disabled:hover:text-dark-600 group-hover/priority:opacity-100 group-focus-within/priority:opacity-100 dark:text-gray-400 dark:hover:bg-dark-600 dark:hover:text-primary-400 [@media(hover:none)]:opacity-100"
      :class="{ '!opacity-100': editing || dirty }"
      :disabled="saving || stepValue <= MIN_VALUE"
      :title="decrementLabel"
      :aria-label="decrementLabel"
      :data-testid="testId + '-decrement'"
      @mousedown="editing && $event.preventDefault()"
      @click="step(-1)"
    >
      <svg class="h-3 w-3" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round">
        <path d="M2.5 6h7" />
      </svg>
    </button>

    <input
      v-if="editing"
      ref="inputRef"
      v-model="inputValue"
      type="text"
      inputmode="numeric"
      class="h-full border-0 bg-transparent p-0 text-center font-mono text-sm tabular-nums text-gray-900 focus:outline-none focus:ring-0 dark:text-white"
      :class="isLoadFactor ? 'w-12' : 'w-10'"
      :aria-label="fieldLabel"
      :placeholder="draft === null ? String(automaticValue) : undefined"
      :title="editHint"
      :data-testid="testId + '-input'"
      @keydown.enter.prevent="commitInput"
      @keydown.esc.prevent="cancelInput"
      @keydown.up.prevent="nudgeInput(1)"
      @keydown.down.prevent="nudgeInput(-1)"
      @blur="commitInput"
    />
    <button
      v-else
      type="button"
      class="relative flex h-full min-w-[2rem] items-center justify-center px-1 font-mono text-sm tabular-nums transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500"
      :class="valueClass"
      :disabled="saving"
      :title="draft === null ? t('admin.accounts.loadFactorDefaultHint') + '. ' + editHint : editHint"
      :aria-label="isLoadFactor ? fieldLabel + ': ' + displayValue : undefined"
      :data-testid="testId + '-value'"
      @click="startEditing"
    >
      {{ displayValue }}
      <span
        v-if="saving"
        class="absolute -right-0.5 top-1 h-1.5 w-1.5 animate-pulse rounded-full bg-primary-500"
        :data-testid="testId + '-saving'"
      />
    </button>

    <button
      type="button"
      class="flex h-full w-6 items-center justify-center rounded-r-lg text-gray-500 opacity-0 transition hover:bg-gray-200/70 hover:text-primary-600 focus:opacity-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 disabled:cursor-not-allowed disabled:text-gray-300 disabled:hover:bg-transparent disabled:hover:text-gray-300 dark:disabled:text-dark-600 dark:disabled:hover:text-dark-600 group-hover/priority:opacity-100 group-focus-within/priority:opacity-100 dark:text-gray-400 dark:hover:bg-dark-600 dark:hover:text-primary-400 [@media(hover:none)]:opacity-100"
      :class="{ '!opacity-100': editing || dirty }"
      :disabled="saving || stepValue >= maxValue"
      :title="incrementLabel"
      :aria-label="incrementLabel"
      :data-testid="testId + '-increment'"
      @mousedown="editing && $event.preventDefault()"
      @click="step(1)"
    >
      <svg class="h-3 w-3" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round">
        <path d="M2.5 6h7M6 2.5v7" />
      </svg>
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { extractApiErrorMessage } from '@/utils/apiError'
import type { Account, UpdateAccountRequest } from '@/types'

const MIN_VALUE = 1
// 连续点击时合并为一次保存，避免每次 +/- 都打一次接口
const SAVE_DEBOUNCE_MS = 450

const props = defineProps<{
  account: Account
  field: 'priority' | 'load_factor'
  saveAccount: (id: number, updates: UpdateAccountRequest) => Promise<Account>
}>()
const emit = defineEmits<{
  (e: 'updated', account: Account): void
  (e: 'error', message: string): void
}>()

const { t } = useI18n()

const isLoadFactor = computed(() => props.field === 'load_factor')
const testId = computed(() => isLoadFactor.value ? 'account-load-factor' : 'account-priority')
const maxValue = computed(() => isLoadFactor.value ? 10000 : 9999)
const automaticValue = computed(() => Math.max(MIN_VALUE, props.account.concurrency))
const savedValue = computed(() => {
  if (!isLoadFactor.value) return props.account.priority
  const value = props.account.load_factor
  return value != null && value > 0 ? value : null
})
const draft = ref(savedValue.value)
const saving = ref(false)
const editing = ref(false)
const inputValue = ref('')
const inputRef = ref<HTMLInputElement | null>(null)
let saveTimer: ReturnType<typeof setTimeout> | null = null

const dirty = computed(() => draft.value !== savedValue.value)
const displayValue = computed(() => draft.value ?? automaticValue.value)
const fieldLabel = computed(() => t(isLoadFactor.value ? 'admin.accounts.columns.loadFactor' : 'admin.accounts.columns.priority'))
const decrementLabel = computed(() => t(isLoadFactor.value ? 'admin.accounts.loadFactorQuick.decrease' : 'admin.accounts.priorityQuick.raise'))
const incrementLabel = computed(() => t(isLoadFactor.value ? 'admin.accounts.loadFactorQuick.increase' : 'admin.accounts.priorityQuick.lower'))
const editHint = computed(() => t(isLoadFactor.value ? 'admin.accounts.loadFactorQuick.editHint' : 'admin.accounts.priorityQuick.editHint'))
const valueClass = computed(() => {
  if (draft.value === null) return 'text-gray-400 dark:text-gray-500'
  if (dirty.value) return 'font-semibold text-primary-600 dark:text-primary-400'
  return 'text-gray-700 hover:text-gray-900 dark:text-gray-300 dark:hover:text-white'
})

const clamp = (value: number) => Math.min(maxValue.value, Math.max(MIN_VALUE, Math.round(value)))

const parseInput = () => {
  const text = inputValue.value.trim()
  if (!isLoadFactor.value) {
    const value = Number.parseInt(text, 10)
    return Number.isFinite(value) ? value : undefined
  }
  if (!text) return null
  const value = Number(text)
  if (!/^\d+$/.test(text) || value > maxValue.value) return undefined
  return value === 0 ? null : value
}

const stepValue = computed(() => {
  if (!editing.value) return displayValue.value
  const parsed = parseInput()
  if (parsed === null) return automaticValue.value
  return parsed ?? displayValue.value
})

watch(
  savedValue,
  (next) => {
    if (!saving.value && !saveTimer && !editing.value) draft.value = next
  }
)

const clearTimer = () => {
  if (saveTimer) {
    clearTimeout(saveTimer)
    saveTimer = null
  }
}

const save = async () => {
  clearTimer()
  const target = draft.value
  if (target === savedValue.value) return
  saving.value = true
  try {
    const updated = await props.saveAccount(props.account.id, { [props.field]: target ?? 0 })
    emit('updated', updated)
  } catch (error) {
    draft.value = savedValue.value
    const message = t(isLoadFactor.value ? 'admin.accounts.loadFactorQuick.failed' : 'admin.accounts.priorityQuick.failed')
    emit('error', extractApiErrorMessage(error, message))
  } finally {
    saving.value = false
  }
}

const scheduleSave = () => {
  clearTimer()
  saveTimer = setTimeout(() => void save(), SAVE_DEBOUNCE_MS)
}

const step = (delta: number) => {
  if (saving.value) return
  const current = stepValue.value
  const next = clamp(current + delta)
  if (next === current) return
  editing.value = false
  draft.value = next
  scheduleSave()
}

const startEditing = async () => {
  if (saving.value) return
  clearTimer()
  inputValue.value = draft.value === null ? '' : String(draft.value)
  editing.value = true
  await nextTick()
  inputRef.value?.focus()
  inputRef.value?.select()
}

const nudgeInput = (delta: number) => {
  const current = stepValue.value
  const next = clamp(current + delta)
  if (next !== current) inputValue.value = String(next)
}

const commitInput = () => {
  if (!editing.value) return
  editing.value = false
  const parsed = parseInput()
  if (parsed === undefined && isLoadFactor.value) {
    draft.value = savedValue.value
    emit('error', t('admin.accounts.loadFactorQuick.invalid'))
    return
  }
  if (parsed !== undefined) draft.value = parsed === null ? null : clamp(parsed)
  void save()
}

const cancelInput = () => {
  editing.value = false
  if (!saving.value) draft.value = savedValue.value
}

onBeforeUnmount(() => {
  // 翻页或隐藏列时，发出尚未保存的微调。
  if (saveTimer) void save()
})
</script>
