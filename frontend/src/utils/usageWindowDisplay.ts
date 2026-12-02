import { ref, watch } from 'vue'

// ===== Browser-local toggle (default on), shared by every usage cell =====
// Hides a 5h window the upstream does not enforce (only local rolling stats,
// while the 7d window has a real upstream observation).

const STORAGE_KEY = 'account-usage-hide-unavailable-5h-window'

const loadEnabled = (): boolean => {
  try {
    return localStorage.getItem(STORAGE_KEY) !== 'false'
  } catch {
    return true
  }
}

export const hideUnavailableFiveHourWindow = ref(loadEnabled())

watch(hideUnavailableFiveHourWindow, (enabled) => {
  try {
    localStorage.setItem(STORAGE_KEY, String(enabled))
  } catch {
    // Storage unavailable (private mode / quota); keep the in-memory value.
  }
})
