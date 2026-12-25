<template>
  <div class="mt-3 space-y-3 text-xs text-gray-600 dark:text-gray-300">
    <label class="block">
      {{ t('admin.channels.form.defaultVideoResolution') }}
      <select class="input mt-1 block w-52 text-sm" :value="entry.default_video_resolution || ''"
        @change="emit('update', { ...entry, default_video_resolution: ($event.target as HTMLSelectElement).value })">
        <option value="">{{ t('admin.channels.form.videoAuto') }}</option>
        <option v-if="entry.default_video_resolution && !labels.includes(entry.default_video_resolution)"
          :value="entry.default_video_resolution">{{ entry.default_video_resolution }}</option>
        <option v-for="res in labels" :key="res" :value="res">{{ res }}</option>
      </select>
    </label>
    <div class="grid grid-cols-[minmax(0,1fr)_1fr_1fr_auto] items-center gap-2">
      <span>{{ t('admin.channels.form.resolution') }}</span>
      <span>{{ t('admin.channels.form.videoBase') }} ($/MTok)</span>
      <span>{{ t('admin.channels.form.videoInput') }} ($/MTok)</span>
      <span />
      <template v-for="res in labels" :key="res">
        <span v-if="catalog.has(res)" class="truncate">{{ res }}</span>
        <input v-else class="input min-w-0 text-xs" :value="res"
          :aria-label="t('admin.channels.form.resolution')" @change="rename(res, $event)" />
        <input v-for="label in [res, res + ':video']" :key="label"
          class="input min-w-0 text-xs" type="number" min="0" step="any"
          :aria-label="label" :value="prices.get(label)" :placeholder="placeholder(label)"
          @input="update(label, ($event.target as HTMLInputElement).value)" />
        <button type="button" class="text-xs text-primary-600 disabled:opacity-40"
          :disabled="catalog.has(res) && !prices.has(res) && !prices.has(res + ':video')"
          @click="remove(res)">
          {{ catalog.has(res) ? t('admin.channels.form.resetVideoTier') : t('common.delete') }}
        </button>
      </template>
    </div>
    <div class="flex items-center gap-2">
      <input v-model="draft" class="input w-40 text-xs" placeholder="1440p"
        :aria-label="t('admin.channels.form.resolution')" @keydown.enter.prevent="add" />
      <button type="button" class="text-primary-600 disabled:opacity-40" :disabled="!valid" @click="add">
        + {{ t('admin.channels.form.addTier') }}
      </button>
    </div>
    <p v-if="invalidRename || (draft && !valid)" class="text-red-500">{{ t('admin.channels.form.videoTierInvalid') }}</p>
    <p>{{ t('admin.channels.form.videoTierHelp') }}</p>
    <p>{{ t('admin.channels.form.videoTokenHint') }}</p>
    <p>{{ t('admin.channels.form.videoFallback') }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import channelsAPI from '@/api/admin/channels'
import { perTokenToMTok, type PricingFormEntry } from './types'

const { t } = useI18n()
const props = defineProps<{ entry: PricingFormEntry }>()
const emit = defineEmits<{ update: [entry: PricingFormEntry] }>()
const official = ref(new Map<string, number>())
const single = computed(() => props.entry.models.length === 1 && !props.entry.models[0].includes('*')
  ? props.entry.models[0] : '')

watch(single, async (model, _, onCleanup) => {
  official.value = new Map()
  if (!model) return
  let stale = false
  onCleanup(() => { stale = true })
  try {
    const data = await channelsAPI.getModelDefaultPricing(model)
    if (stale || data.billing_mode !== 'video_token') return
    for (const iv of data.intervals ?? []) {
      if (iv.tier_label && iv.output_price != null) official.value.set(iv.tier_label, Number(perTokenToMTok(iv.output_price)))
    }
  } catch {
    // Manual prices remain editable if the catalog is unavailable.
  }
}, { immediate: true })

const resolution = (label: string) => label.replace(/:video$/, '')
const prices = computed(() => new Map(props.entry.intervals.map(iv => [iv.tier_label, iv.output_price])))
const catalog = computed(() => new Set(Array.from(official.value.keys(), resolution)))
const labels = computed(() => [...new Set([...catalog.value, ...Array.from(prices.value.keys(), resolution)])])
const draft = ref('')
const invalidRename = ref(false)
const available = (res: string) => /^[a-z0-9][a-z0-9._-]{0,9}$/.test(res) && !labels.value.includes(res)
const valid = computed(() => available(draft.value.trim().toLowerCase()))

function placeholder(label: string) {
  const price = official.value.get(label)
  return price != null ? String(price) : single.value ? '—' : t('admin.channels.form.videoOfficial')
}

function save(intervals: PricingFormEntry['intervals'], defaultResolution = props.entry.default_video_resolution) {
  invalidRename.value = false
  emit('update', { ...props.entry, default_video_resolution: defaultResolution,
    intervals: intervals.map((iv, sort_order) => ({ ...iv, sort_order })) })
}

function rename(res: string, event: Event) {
  const input = event.target as HTMLInputElement
  const next = input.value.trim().toLowerCase()
  input.value = res
  invalidRename.value = next !== res && !available(next)
  if (next === res || invalidRename.value) return
  save(props.entry.intervals.map(iv => resolution(iv.tier_label) === res
    ? { ...iv, tier_label: next + iv.tier_label.slice(res.length) } : iv),
    props.entry.default_video_resolution === res ? next : props.entry.default_video_resolution)
}

function remove(res: string) {
  save(props.entry.intervals.filter(iv => resolution(iv.tier_label) !== res),
    !catalog.value.has(res) && props.entry.default_video_resolution === res ? '' : props.entry.default_video_resolution)
}

function add() {
  if (!valid.value) return
  update(draft.value.trim().toLowerCase(), '')
  draft.value = ''
}

function update(label: string, price: string) {
  const res = resolution(label)
  const intervals = props.entry.intervals.filter(iv => iv.tier_label !== label &&
    !(resolution(iv.tier_label) === res && iv.output_price == null))
  const empty = !catalog.value.has(res) && !intervals.some(iv => resolution(iv.tier_label) === res)
  const index = props.entry.intervals.findIndex(iv => iv.tier_label === label)
  if (price !== '' || empty) intervals.splice(index < 0 ? intervals.length : index, 0, {
    tier_label: label, output_price: price || null, min_tokens: 0, max_tokens: null,
    input_price: null, cache_write_price: null, cache_read_price: null,
    input_multiplier: null, output_multiplier: null, cache_write_multiplier: null,
    cache_read_multiplier: null, per_request_price: null, sort_order: intervals.length
  })
  save(intervals)
}
</script>
