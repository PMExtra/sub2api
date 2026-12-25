<template>
  <section v-if="rows.length || failed" class="mb-3 rounded-xl border border-amber-200 bg-amber-50/50 p-4 dark:border-amber-900 dark:bg-amber-950/20">
    <div class="flex items-center justify-between gap-3">
      <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('usage.pendingVideos.title') }} · {{ total }}</h3>
      <button v-if="failed" class="text-xs text-amber-700 dark:text-amber-300" @click="load()">{{ t('usage.pendingVideos.retry') }}</button>
      <span v-else class="text-xs text-gray-500 dark:text-gray-400">{{ t('usage.pendingVideos.excluded') }}</span>
    </div>
    <ul class="divide-y divide-amber-200/60 dark:divide-amber-900">
      <li v-for="row in rows" :key="row.id" class="flex flex-wrap items-center gap-x-5 gap-y-2 py-3 text-sm text-gray-700 last:pb-0 dark:text-gray-200">
        <div class="min-w-0 flex-1 basis-52">
          <div class="truncate font-medium">{{ row.model }}</div>
          <div class="truncate text-xs text-gray-500 dark:text-gray-400" :title="row.request_id">
            {{ row.request_id || t('usage.pendingVideos.submitting') }}
          </div>
        </div>
        <div class="min-w-0 max-w-56 text-xs">
          <div v-if="admin" class="truncate">{{ row.user?.email || '#' + row.user_id }}</div>
          <div class="truncate">{{ row.api_key?.name || 'Key #' + row.api_key_id }}</div>
          <time class="text-gray-500 dark:text-gray-400" :datetime="row.created_at">{{ formatDateTime(row.created_at) }}</time>
        </div>
        <span class="tabular-nums">{{ row.billing_type === 1 ? t('usage.pendingVideos.subscription') : t('usage.pendingVideos.frozen', { amount: 'USD ' + formatCostFixed(row.frozen_amount ?? 0, 8) }) }}</span>
        <div class="flex items-center gap-2">
          <span class="rounded-full bg-amber-100 px-2 py-1 text-xs font-medium text-amber-800 dark:bg-amber-900 dark:text-amber-100">{{ t('usage.pendingVideos.status') }}</span>
          <span class="min-w-24 text-xs tabular-nums">{{ t('usage.pendingVideos.wait', { time: elapsed(row) }) }}</span>
        </div>
      </li>
    </ul>
    <div v-if="total > pageSize" class="mt-3 flex items-center justify-end gap-3 text-xs">
      <button class="disabled:opacity-40" :disabled="page === 1" :aria-label="t('usage.pendingVideos.prev')" @click="load(page - 1)">←</button>
      {{ page }} / {{ Math.ceil(total / pageSize) }}
      <button class="disabled:opacity-40" :disabled="page * pageSize >= total" :aria-label="t('usage.pendingVideos.next')" @click="load(page + 1)">→</button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient } from '@/api/client'
import type { UsageLog, UsageQueryParams, PaginatedResponse } from '@/types'
import { formatCostFixed, formatDateTime } from '@/utils/format'

const props = defineProps<{ filters: UsageQueryParams; admin?: boolean; loading: boolean }>()
const emit = defineEmits<{ settled: [] }>()
const { t } = useI18n()
const rows = ref<UsageLog[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 5
const failed = ref(false)
const now = ref(Date.now())
let fetchedAt = now.value
let request: AbortController | undefined
let timer: ReturnType<typeof setTimeout> | undefined
let clock: ReturnType<typeof setInterval> | undefined

function elapsed(row: UsageLog) {
  const seconds = (row.wait_seconds ?? 0) + Math.max(0, Math.floor((now.value - fetchedAt) / 1000))
  return [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60]
    .map(n => String(n).padStart(2, '0')).join(':')
}

function stop() {
  request?.abort()
  clearTimeout(timer)
  clearInterval(clock)
}

async function load(target = page.value, poll = false) {
  stop()
  const controller = new AbortController()
  request = controller
  try {
    const { data } = await apiClient.get<PaginatedResponse<UsageLog>>(props.admin ? '/admin/usage' : '/usage', {
      params: { ...props.filters, pending_videos: true, page: target, page_size: pageSize },
      signal: controller.signal
    })
    if (controller.signal.aborted) return
    const changed = poll && (data.total < total.value || rows.value.some(row => !data.items.some(item => item.id === row.id)))
    failed.value = false
    total.value = data.total
    rows.value = data.items
    page.value = target
    now.value = fetchedAt = Date.now()
    if (changed) emit('settled')
    if (!data.items.length && data.total > 0 && target > 1) {
      void load(1)
      return
    }
  } catch {
    if (controller.signal.aborted) return
    failed.value = true
  }
  if (rows.value.length) clock = setInterval(() => { now.value = Date.now() }, 1000)
  timer = setTimeout(() => void load(page.value, true), rows.value.length ? 10000 : 60000)
}

watch(() => props.filters, () => {
  stop()
  rows.value = []
  total.value = 0
  page.value = 1
  if (!props.loading) void load()
}, { deep: true })
watch(() => props.loading, loading => {
  if (!loading) void load()
}, { immediate: true })
onUnmounted(stop)
</script>
