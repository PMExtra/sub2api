<template>
  <button
    type="button"
    :data-sort-key="sortKey"
    :aria-pressed="order != null"
    :title="title"
    :class="[
      'group/sort -mx-1 -my-1 inline-flex items-center gap-0.5 rounded px-1 py-1 uppercase tracking-wider transition-colors',
      'hover:bg-gray-100 hover:text-gray-700 focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 dark:hover:bg-dark-700 dark:hover:text-gray-200',
      order != null ? 'text-primary-600 dark:text-primary-400' : ''
    ]"
    @click.stop="emit('sort')"
  >
    <slot />
    <!-- Only the active column shows an arrow; inactive labels reserve no space for one. -->
    <svg
      v-if="order != null"
      class="h-3 w-3 shrink-0"
      viewBox="0 0 12 12"
      fill="none"
      stroke="currentColor"
      stroke-width="1.75"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
      :data-sort-indicator="order"
    >
      <path v-if="order === 'asc'" d="M6 10V2M2.5 5.5L6 2l3.5 3.5" />
      <path v-else d="M6 2v8M2.5 6.5L6 10l3.5-3.5" />
    </svg>
  </button>
</template>

<script setup lang="ts">
defineProps<{
  sortKey: string
  /** Current order when this key is the active sort, otherwise null. */
  order: 'asc' | 'desc' | null
  /** What the next click does. */
  title?: string
}>()

const emit = defineEmits<{ (e: 'sort'): void }>()
</script>
