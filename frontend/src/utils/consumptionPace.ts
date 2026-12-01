import { ref, watch } from 'vue'

/**
 * Consumption pace of an upstream quota window:
 *   pace = used fraction / elapsed fraction of the window
 * 1.0 means usage is on track to reach exactly 100% at reset; above 1.0 the quota
 * runs out before the window resets (assuming the current rate holds).
 *
 * Only meaningful for windows whose reset time comes from the upstream and whose
 * length is known: a fixed duration, a calendar month ending at the reset, or an
 * explicit start time.
 */
export type PaceWindow = number | 'month' | { startsAt: string }

export const PACE_WINDOW_5H = 5 * 60 * 60 * 1000
export const PACE_WINDOW_7D = 7 * 24 * 60 * 60 * 1000

/**
 * Display threshold: show once either the window progress or the usage reaches it.
 * Upstreams mostly report whole-percent usage, so the pace error is about 1/used%;
 * before 5% used, only enough elapsed time keeps the ratio meaningful.
 */
export const PACE_MIN_PROGRESS = 0.05
export const PACE_MIN_UTILIZATION = 5

/** Maps the provider window names used by CN-vendor quota tiers. */
export const paceWindowFor = (window: string): PaceWindow | null => {
  if (window === '5h') return PACE_WINDOW_5H
  if (window === 'weekly') return PACE_WINDOW_7D
  if (window === 'monthly') return 'month'
  return null
}

export interface ConsumptionPace {
  /** Pace rounded to one decimal, the value both shown and used for coloring. */
  pace: number
  /** Elapsed fraction of the window (0-1). */
  progress: number
}

const oneMonthBefore = (date: Date): Date => {
  const start = new Date(date.getTime())
  const day = start.getDate()
  start.setDate(1)
  start.setMonth(start.getMonth() - 1)
  const daysInMonth = new Date(start.getFullYear(), start.getMonth() + 1, 0).getDate()
  start.setDate(Math.min(day, daysInMonth))
  return start
}

const windowStartMs = (window: PaceWindow, resetsAt: Date): number => {
  if (typeof window === 'number') return resetsAt.getTime() - window
  if (window === 'month') return oneMonthBefore(resetsAt).getTime()
  return new Date(window.startsAt).getTime()
}

export function computeConsumptionPace(
  utilization: number,
  resetsAt: string | null | undefined,
  window: PaceWindow | null | undefined,
  now: Date
): ConsumptionPace | null {
  if (window == null || !resetsAt) return null
  if (!Number.isFinite(utilization) || utilization <= 0) return null

  const reset = new Date(resetsAt)
  const endMs = reset.getTime()
  const startMs = windowStartMs(window, reset)
  const nowMs = now.getTime()
  if (!Number.isFinite(endMs) || !Number.isFinite(startMs) || endMs <= startMs) return null
  // Reset already passed (stale data) or the window has not started yet.
  if (nowMs >= endMs || nowMs <= startMs) return null

  const progress = (nowMs - startMs) / (endMs - startMs)
  if (progress < PACE_MIN_PROGRESS && utilization < PACE_MIN_UTILIZATION) return null

  const pace = Math.round((utilization / 100 / progress) * 10) / 10
  return { pace, progress }
}

// ===== Browser-local toggle (default on), shared by every usage bar =====

const STORAGE_KEY = 'account-usage-show-consumption-pace'

const loadEnabled = (): boolean => {
  try {
    return localStorage.getItem(STORAGE_KEY) !== 'false'
  } catch {
    return true
  }
}

export const consumptionPaceEnabled = ref(loadEnabled())

watch(consumptionPaceEnabled, (enabled) => {
  try {
    localStorage.setItem(STORAGE_KEY, String(enabled))
  } catch {
    // Storage unavailable (private mode / quota); keep the in-memory value.
  }
})
