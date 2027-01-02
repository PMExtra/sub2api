<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Chart as ChartJS, BarElement, CategoryScale, Legend, LinearScale, Tooltip } from 'chart.js'
import { Bar } from 'vue-chartjs'
import type { QualityDashboard } from '@/api/admin/ops'
import { formatHistoryLabel } from '../utils/opsFormatters'

ChartJS.register(BarElement, CategoryScale, Legend, LinearScale, Tooltip)

const props = defineProps<{ data: QualityDashboard | null; failed: boolean; timeRange: string }>()
const { t } = useI18n()
const known = computed(() => (props.data?.healthy ?? 0) + (props.data?.degraded ?? 0))
const ratio = computed(() => known.value && props.data
  ? ((100 * props.data.degraded) / known.value).toFixed(1) + '%'
  : '—')
const totals = computed(() => props.data?.history.reduce((sum, b) => ({
  count: sum.count + b.new_degraded,
  passive: sum.passive + b.passive
}), { count: 0, passive: 0 }))
const statuses = [
  ['healthy', '#10b981'],
  ['degraded', '#f43f5e'],
  ['inconclusive', '#eab308'],
  ['failed', '#94a3b8']
] as const
const chart = computed(() => {
  const d = props.data
  if (!d || !d.history.length) return null
  const start = Date.parse(d.start)
  const step = d.step_seconds * 1000
  const length = Math.ceil((Date.parse(d.end) - start) / step)
  const buckets = new Map(d.history.map(b => [b.index, b]))
  const range = step * length >= 86400000 ? '24h' : props.timeRange
  const labels = Array.from({ length }, (_, i) => formatHistoryLabel(new Date(start + i * step).toISOString(), range))
  return {
    labels,
    datasets: statuses.map(([key, color]) => ({
      label: t('admin.quality.' + key),
      backgroundColor: color,
      maxBarThickness: 24,
      data: labels.map((_, i) => buckets.get(i)?.[key] ?? 0)
    }))
  }
})
const options = {
  responsive: true,
  maintainAspectRatio: false,
  animation: false as const,
  interaction: { mode: 'index' as const, intersect: false },
  plugins: { legend: { position: 'bottom' as const, labels: { usePointStyle: true, boxWidth: 7, boxHeight: 7 } } },
  scales: {
    x: { stacked: true, grid: { display: false }, ticks: { maxTicksLimit: 7, maxRotation: 0 } },
    y: { stacked: true, beginAtZero: true, ticks: { precision: 0 }, grid: { color: '#94a3b826' } }
  }
}
</script>

<template>
  <section v-if="failed || data" class="card p-4 md:p-5">
    <h3 class="text-sm font-bold text-gray-900 dark:text-white">{{ t('admin.ops.quality.title') }}</h3>
    <p v-if="failed" role="alert" class="mt-3 text-sm text-rose-500">{{ t('admin.ops.quality.error') }}</p>
    <div v-else-if="data" class="mt-4 grid gap-6 lg:grid-cols-3">
      <div class="flex flex-col justify-center gap-3">
        <div class="flex flex-wrap items-baseline gap-3">
          <span class="text-sm font-medium">{{ t('admin.ops.quality.ratio') }}</span>
          <strong class="text-3xl tabular-nums text-gray-900 dark:text-white">{{ ratio }}</strong>
          <span class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.ops.quality.coverage', { known, total: data.total }) }}</span>
        </div>
        <div v-if="known" class="flex h-2 overflow-hidden rounded-full bg-gray-200 dark:bg-dark-600">
          <div class="bg-rose-500" :style="{ width: (100 * data.degraded / known) + '%' }" />
          <div class="bg-emerald-500" :style="{ width: (100 * data.healthy / known) + '%' }" />
        </div>
        <dl class="space-y-1.5 text-sm tabular-nums text-gray-700 dark:text-gray-200">
          <div class="flex justify-between"><dt>{{ t('admin.quality.degraded') }}</dt><dd class="font-semibold text-rose-500">{{ data.degraded }}</dd></div>
          <div class="flex justify-between"><dt>{{ t('admin.quality.healthy') }}</dt><dd class="font-semibold text-emerald-600">{{ data.healthy }}</dd></div>
          <div class="flex justify-between"><dt>{{ t('admin.ops.quality.unknown') }}</dt><dd>{{ data.total - known }}</dd></div>
        </dl>
        <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('admin.ops.quality.ratioHint') }}</p>
      </div>
      <div class="min-w-0 lg:col-span-2">
        <div class="flex flex-wrap justify-between gap-2 text-xs text-gray-500 dark:text-gray-400">
          <h4 class="font-semibold">{{ t('admin.ops.quality.trend') }}</h4>
          <span v-if="totals">{{ t('admin.ops.quality.summary', totals) }}</span>
        </div>
        <div class="mt-3 h-48">
          <Bar v-if="chart" :data="chart" :options="options" :aria-label="t('admin.ops.quality.trend')" />
          <div v-else class="flex h-full items-center justify-center rounded-xl bg-gray-50 text-xs text-gray-500 dark:bg-dark-900">
            {{ t('admin.ops.quality.empty') }}
          </div>
        </div>
      </div>
    </div>
  </section>
</template>
