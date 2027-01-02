<template>
  <BaseDialog :show="true" :title="t('admin.quality.title')" width="wide" @close="close">
    <div class="space-y-4 text-sm text-gray-700 dark:text-gray-200">
      <div class="space-y-1 rounded-lg bg-gray-50 p-3 dark:bg-dark-900">
        <p class="font-medium">{{ t('admin.quality.scope') }}</p>
        <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('admin.quality.help') }}</p>
      </div>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <span aria-live="polite">{{ t('admin.quality.progress', { done, total: eligible.length }) }}</span>
        <button class="btn btn-primary btn-sm" :disabled="running || !eligible.length" @click="run">
          {{ running ? t('admin.scheduledTests.running') : t('admin.quality.start') }}
        </button>
      </div>
      <div class="max-h-96 divide-y divide-gray-100 overflow-y-auto dark:divide-dark-700">
        <div v-for="row in rows" :key="row.id" class="space-y-1 py-3">
          <div class="flex items-center justify-between gap-3">
            <span class="truncate font-medium">{{ row.name }} <span class="text-xs text-gray-400">#{{ row.id }}</span></span>
            <span class="shrink-0 font-medium" :class="qualityColor(row.status)">
              {{ t('admin.quality.' + row.status) }}
            </span>
          </div>
          <div v-if="row.report" class="flex flex-wrap gap-x-4 gap-y-1 text-xs text-gray-500 dark:text-gray-400">
            <span>{{ formatDateTime(row.report.checked_at) }}</span>
            <span>{{ row.report.latency_ms }} ms</span>
            <span v-if="row.report.returned_model" class="break-all">{{ t('admin.quality.returned') }} {{ row.report.returned_model }}</span>
            <span>{{ row.report.model }}</span>
            <span v-if="row.report.source">{{ t('admin.ops.quality.' + row.report.source) }}</span>
            <span v-if="row.report.signal">{{ row.report.observed_model }} · {{ row.report.signal }}</span>
            <span v-if="row.report.fingerprint">
              {{ t('admin.ops.quality.match') }} {{ row.report.fingerprint }}
              {{ row.report.probability != null ? (row.report.probability * 100).toFixed(1) + '%' : '' }}
            </span>
            <span v-if="row.report.method === 'top_p_audio' || !row.report.method">top_p {{ row.report.top_p ?? '—' }}</span>
            <span v-if="row.report.audio">{{ t('admin.quality.audio.' + row.report.audio) }}</span>
          </div>
          <p v-if="row.error || row.report?.error" class="break-words text-xs text-red-500">{{ row.error || row.report?.error }}</p>
        </div>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { adminAPI } from '@/api/admin'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'
import { qualityColor, type QualityTarget } from './qualityCheck'

const props = defineProps<{ targets: QualityTarget[] }>()
const emit = defineEmits(['close', 'updated'])
const { t } = useI18n()
const running = ref(false)
const done = ref(0)
const controller = new AbortController()
const rows = ref(props.targets.map(target => ({
  ...target,
  status: target.unsupported ? 'skipped' : target.previous?.status ?? 'pending',
  report: target.unsupported ? undefined : target.previous,
  error: ''
})))
const eligible = computed(() => rows.value.filter(row => !row.unsupported))

function close() {
  controller.abort()
  if (done.value) emit('updated')
  emit('close')
}
onBeforeUnmount(() => controller.abort())

async function run() {
  if (running.value) return
  running.value = true
  done.value = 0
  const queue = eligible.value
  for (const row of queue) {
    row.status = 'pending'
    row.report = undefined
    row.error = ''
  }
  let index = 0
  async function worker() {
    while (!controller.signal.aborted && index < queue.length) {
      const row = queue[index++]
      row.status = 'running'
      try {
        row.report = await adminAPI.accounts.checkQuality(row.id, controller.signal)
        row.status = row.report.status
      } catch (err) {
        if (controller.signal.aborted) return
        if ((err as { reason?: string } | null)?.reason === 'QUALITY_UNSUPPORTED') {
          row.unsupported = true
          row.status = 'skipped'
          continue
        }
        row.status = 'failed'
        row.error = extractApiErrorMessage(err, t('admin.quality.failed'))
      }
      done.value++
    }
  }
  await Promise.all(Array.from({ length: Math.min(4, queue.length) }, worker))
  running.value = false
}
</script>
