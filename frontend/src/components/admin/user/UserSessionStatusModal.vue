<template>
  <BaseDialog :show="true" :title="t('admin.groups.sessions.status')" width="wide" @close="emit('close')">
    <div class="mb-3 flex items-center justify-between gap-2">
      <span class="break-all">#{{ user.id }} {{ user.email }}</span>
      <button class="btn btn-secondary btn-sm" :disabled="loading" @click="load">{{ t('common.refresh') }}</button>
    </div>
    <p v-if="loading">{{ t('common.loading') }}</p>
    <p v-else-if="!groups" role="alert">{{ t('admin.groups.sessions.loadFailed') }}</p>
    <p v-else-if="!groups.length">{{ t('admin.groups.sessions.noGroups') }}</p>
    <div v-else class="overflow-auto">
      <table class="w-full whitespace-nowrap text-left text-sm">
        <thead>
          <tr>
            <th v-for="col in columns" :key="col" class="p-2">{{ t('admin.groups.sessions.' + col) }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="g in groups" :key="g.group_id" class="border-t dark:border-dark-600">
            <td class="p-2">#{{ g.group_id }} {{ g.group_name }}</td>
            <td class="p-2">{{ limit(g.max_sessions) }}</td>
            <td class="p-2">{{ g.max_sessions_override == null ? t('admin.groups.sessions.inherit') : limit(g.max_sessions_override) }}</td>
            <td class="p-2 font-semibold">{{ limit(g.limit) }}</td>
            <td v-if="!g.limit || !g.usage" colspan="3" class="p-2 text-center text-gray-500">
              {{ t(g.limit ? 'admin.groups.sessions.unknown' : 'admin.groups.sessions.off') }}
            </td>
            <template v-else>
              <td class="p-2">{{ g.usage.confirmed }}</td>
              <td class="p-2">{{ g.usage.reserved }}</td>
              <td class="p-2">{{ g.usage.retry_after ? t('admin.groups.sessions.seconds', { n: g.usage.retry_after }) : '—' }}</td>
            </template>
          </tr>
        </tbody>
      </table>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { adminAPI } from '@/api/admin'
import type { UserGroupSessionStatus } from '@/api/admin/users'
import type { AdminUser } from '@/types'

const props = defineProps<{ user: AdminUser }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const groups = ref<UserGroupSessionStatus[] | null>(null)
const columns = ['group', 'default', 'override', 'effective', 'confirmed', 'reserved', 'wait']
const loading = ref(true)
const limit = (n: number) => n || t('admin.groups.sessions.unlimited')
async function load() {
  loading.value = true
  try {
    groups.value = await adminAPI.users.getSessionStatus(props.user.id)
  } catch {
    groups.value = null
  } finally {
    loading.value = false
  }
}
onMounted(load)
</script>
