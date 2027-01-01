<template>
  <BaseDialog :show="true" :title="t('admin.groups.sessions.title')" width="wide" @close="close">
    <p class="mb-4 text-sm">
      <strong>{{ group.name }}</strong> · {{ t('admin.groups.sessions.default') }}
      {{ group.max_sessions || t('admin.groups.sessions.unlimited') }}
    </p>
    <p v-if="loading">{{ t('common.loading') }}</p>
    <div v-else-if="!loaded" role="alert">
      {{ t('admin.groups.sessions.loadFailed') }}
      <button class="btn btn-secondary" @click="load">{{ t('common.refresh') }}</button>
    </div>
    <fieldset v-else :disabled="saving" class="min-w-0 space-y-4">
      <p class="input-hint">{{ t('admin.groups.sessions.help') }}</p>
      <input v-model.trim="query" class="input" type="search" autocomplete="off"
             :placeholder="t('admin.groups.searchUserPlaceholder')" />
      <div v-if="matches.length" class="max-h-40 overflow-auto rounded-lg border dark:border-dark-600">
        <button v-for="user in matches" :key="user.id" type="button"
                class="block w-full px-3 py-2 text-left text-sm hover:bg-gray-100 dark:hover:bg-dark-700"
                @click="add(user)">
          {{ t('common.add') }} · #{{ user.id }} {{ user.email }}
        </button>
      </div>
      <div class="max-h-96 overflow-auto">
        <div v-for="row in rows" :key="row.id" class="flex flex-wrap items-center gap-2 border-b py-2 text-sm dark:border-dark-600">
          <span class="min-w-36 flex-1 break-all">#{{ row.id }} {{ row.email }}</span>
          <select v-model="row.mode" class="input w-auto" :aria-label="row.email">
            <option v-for="mode in modes" :key="mode" :value="mode">{{ t('admin.groups.sessions.' + mode) }}</option>
          </select>
          <input v-if="row.mode === 'custom'" v-model.number="row.value" type="number"
                 :aria-label="t('admin.groups.sessions.limit')" min="1" max="2147483647" step="1" required class="input w-32" />
        </div>
        <p v-if="!rows.length" class="py-4 text-center text-sm text-gray-500">{{ t('admin.groups.sessions.empty') }}</p>
      </div>
      <p v-if="invalid" class="text-sm text-red-600" role="alert">{{ t('admin.groups.sessions.invalid') }}</p>
      <div class="flex flex-wrap items-center gap-3">
        <button class="text-sm text-red-600" :disabled="!rows.length" @click="clear">{{ t('admin.groups.clearAll') }}</button>
        <button class="btn btn-secondary ml-auto" @click="close">{{ t('common.close') }}</button>
        <button class="btn btn-primary" :disabled="invalid || !dirty" @click="save">{{ t('common.save') }}</button>
      </div>
    </fieldset>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { adminAPI } from '@/api/admin'
import { useAppStore } from '@/stores/app'
import type { AdminGroup, AdminUser } from '@/types'

const props = defineProps<{ group: AdminGroup }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const app = useAppStore()
const modes = ['inherit', 'unlimited', 'custom'] as const
type Row = { id: number; email: string; mode: typeof modes[number]; value: number }
const rows = ref<Row[]>([])
const query = ref('')
const matches = ref<AdminUser[]>([])
const loaded = ref(false)
const loading = ref(true)
const saving = ref(false)
const initial = ref('')
const invalid = computed(() => rows.value.some(r => r.mode === 'custom' &&
  (!Number.isInteger(r.value) || r.value < 1 || r.value > 2147483647)))
// Only the search results are paginated. Save the full set for this dialog's group.
const entries = computed(() => rows.value.filter(r => r.mode !== 'inherit').map(r => ({
  user_id: r.id, max_sessions_override: r.mode === 'unlimited' ? 0 : r.value
})))
const dirty = computed(() => JSON.stringify(entries.value) !== initial.value)
let active = true
onUnmounted(() => { active = false })

async function load() {
  loading.value = true
  loaded.value = false
  try {
    const all = await adminAPI.groups.getGroupRateMultipliers(props.group.id)
    if (!Array.isArray(all)) return
    rows.value = all.flatMap((r): Row[] => r.max_sessions_override == null ? [] : [{
      id: r.user_id, email: r.user_email, mode: r.max_sessions_override === 0 ? 'unlimited' : 'custom',
      value: r.max_sessions_override || props.group.max_sessions || 1
    }])
    initial.value = JSON.stringify(entries.value)
    loaded.value = true
  } catch {
    loaded.value = false
  } finally {
    loading.value = false
  }
}
onMounted(load)

watch(query, (term, _, onCleanup) => {
  matches.value = []
  if (!term) return
  let current = true
  const timer = setTimeout(async () => {
    try {
      const result = await adminAPI.users.list(1, 10, { search: term })
      if (current) matches.value = result.items.filter(u => !rows.value.some(r => r.id === u.id))
    } catch {
      if (current) app.showError(t('admin.users.failedToLoad'))
    }
  }, 300)
  onCleanup(() => { current = false; clearTimeout(timer) })
})

function add(user: AdminUser) {
  if (rows.value.some(r => r.id === user.id)) return
  rows.value.unshift({ id: user.id, email: user.email, mode: 'custom', value: props.group.max_sessions || 1 })
  query.value = ''
}

function clear() {
  for (const row of rows.value) row.mode = 'inherit'
}

function close() {
  if (!saving.value) emit('close')
}

async function save() {
  if (!loaded.value || invalid.value || !dirty.value || saving.value) return
  saving.value = true
  try {
    if (entries.value.length) await adminAPI.groups.batchSetGroupSessionOverrides(props.group.id, entries.value)
    else await adminAPI.groups.clearGroupSessionOverrides(props.group.id)
    if (active) {
      app.showSuccess(t('admin.groups.sessions.saved'))
      emit('close')
    }
  } catch {
    if (active) app.showError(t('admin.groups.sessions.saveFailed'))
  } finally {
    saving.value = false
  }
}
</script>
