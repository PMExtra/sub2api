<template>
  <div class="mb-2 flex items-center gap-2">
    <slot>
      <span class="input-label mb-0">{{ t('admin.accounts.modelRestriction') }}</span>
    </slot>
    <div v-if="!disabled" class="ml-auto flex gap-1">
      <button
        type="button"
        class="rounded p-1 text-gray-500 hover:text-primary-600 disabled:opacity-40 dark:text-gray-400"
        :disabled="!mapping"
        :title="t('admin.accounts.copyModelRestriction')"
        :aria-label="t('admin.accounts.copyModelRestriction')"
        @click="copy"
      >
        <Icon name="copy" size="sm" />
      </button>
      <button
        type="button"
        class="rounded p-1 text-gray-500 hover:text-primary-600 dark:text-gray-400"
        :title="t('admin.accounts.pasteModelRestriction')"
        :aria-label="t('admin.accounts.pasteModelRestriction')"
        @click="paste"
      >
        <Icon name="clipboard" size="sm" />
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import {
  buildModelMappingObject,
  isValidWildcardPattern,
  splitModelMappingObject,
  type ModelMappingEntry
} from '@/composables/useModelWhitelist'
import { useAppStore } from '@/stores/app'

defineProps<{ disabled?: boolean }>()
const models = defineModel<string[]>('models')
const mappings = defineModel<ModelMappingEntry[]>('mappings', { required: true })
const mode = defineModel<'whitelist' | 'mapping'>('mode')
const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()
const mapping = computed(() => buildModelMappingObject('combined', models.value ?? [], mappings.value))

function copy() {
  if (!mapping.value) return
  const text = Object.entries(mapping.value).map(pair => pair.join('\t')).join('\n')
  void copyToClipboard(text, t('common.copiedToClipboard'))
}

function parseRows(text: string) {
  const rows = new Map<string, string>()
  for (const line of text.split(/\r?\n/)) {
    if (!line.trim()) continue
    const [from, to, extra] = line.split('\t').map(field => field.trim())
    if (!from || !to || extra !== undefined || !isValidWildcardPattern(from) || to.includes('*')) {
      return null
    }
    if (rows.has(from) && rows.get(from) !== to) return null
    rows.set(from, to)
  }
  return rows.size ? rows : null
}

async function paste() {
  let text: string
  try {
    text = await navigator.clipboard.readText()
  } catch {
    appStore.showError(t('admin.accounts.modelClipboardUnavailable'))
    return
  }
  const rows = parseRows(text)
  if (!rows) {
    appStore.showError(t('admin.accounts.invalidModelClipboard'))
    return
  }
  if (models.value === undefined) {
    // Antigravity only exposes the mapping editor, including identity rows.
    mappings.value = Array.from(rows, ([from, to]) => ({ from, to }))
  } else {
    const { allowedModels, modelMappings } = splitModelMappingObject(Object.fromEntries(rows))
    models.value = allowedModels
    mappings.value = modelMappings
    if (!allowedModels.length) mode.value = 'mapping'
    else if (!modelMappings.length) mode.value = 'whitelist'
  }
  appStore.showSuccess(t('admin.accounts.modelRestrictionPasted', { count: rows.size }))
}
</script>
