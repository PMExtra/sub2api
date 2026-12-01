import { describe, expect, it } from 'vitest'
import {
  computeConsumptionPace,
  PACE_WINDOW_5H,
  PACE_WINDOW_7D,
  paceWindowFor
} from '../consumptionPace'

const HOUR = 60 * 60 * 1000
const now = new Date('2026-12-02T12:00:00Z')
const resetIn = (ms: number) => new Date(now.getTime() + ms).toISOString()

describe('computeConsumptionPace', () => {
  it('20% elapsed with 40% used is 2.0', () => {
    expect(computeConsumptionPace(40, resetIn(4 * HOUR), PACE_WINDOW_5H, now)?.pace).toBe(2)
  })

  it('80% elapsed with 50% used is 0.6 (62.5% rounded to one decimal)', () => {
    expect(computeConsumptionPace(50, resetIn(1 * HOUR), PACE_WINDOW_5H, now)?.pace).toBe(0.6)
  })

  it('works for 7d windows', () => {
    const result = computeConsumptionPace(25, resetIn(3.5 * 24 * HOUR), PACE_WINDOW_7D, now)
    expect(result?.pace).toBe(0.5)
    expect(result?.progress).toBeCloseTo(0.5)
  })

  it('hides only while both progress and usage are below 5%', () => {
    const early5h = resetIn(PACE_WINDOW_5H - 14 * 60 * 1000) // 14 min elapsed (< 5%)
    expect(computeConsumptionPace(4, early5h, PACE_WINDOW_5H, now)).toBeNull()
    // usage reached 5% → shown even though progress is below 5%
    expect(computeConsumptionPace(5, early5h, PACE_WINDOW_5H, now)?.pace).toBe(1.1)
    // progress reached exactly 5% → shown even with low usage
    expect(computeConsumptionPace(1, resetIn(PACE_WINDOW_5H * 0.95), PACE_WINDOW_5H, now)?.pace).toBe(0.2)
  })

  it('surfaces early bursts in a 7d window', () => {
    // 3h into a 7d window (≈1.8%) with 15% used
    const result = computeConsumptionPace(15, resetIn(PACE_WINDOW_7D - 3 * HOUR), PACE_WINDOW_7D, now)
    expect(result?.pace).toBe(8.4)
  })

  it.each([
    ['zero usage', 0, resetIn(HOUR)],
    ['no reset time', 50, null],
    ['reset already passed', 50, resetIn(-HOUR)],
    ['reset beyond window length', 50, resetIn(6 * HOUR)]
  ])('hides when %s', (_name, used, resetsAt) => {
    expect(computeConsumptionPace(used as number, resetsAt as string | null, PACE_WINDOW_5H, now)).toBeNull()
  })

  it('hides when no window is given', () => {
    expect(computeConsumptionPace(50, resetIn(HOUR), null, now)).toBeNull()
  })

  it('uses the calendar month before the reset for monthly windows', () => {
    // Window 2026-11-17 → 2026-12-17 (30 days), now is 15 days in.
    const result = computeConsumptionPace(25, '2026-12-17T12:00:00Z', 'month', now)
    expect(result?.progress).toBeCloseTo(0.5)
    expect(result?.pace).toBe(0.5)
  })

  it('uses an explicit window start', () => {
    const result = computeConsumptionPace(
      30,
      '2026-12-03T12:00:00Z',
      { startsAt: '2026-12-01T12:00:00Z' },
      now
    )
    expect(result?.pace).toBe(0.6)
  })
})

describe('paceWindowFor', () => {
  it('maps CN quota tier windows', () => {
    expect(paceWindowFor('5h')).toBe(PACE_WINDOW_5H)
    expect(paceWindowFor('weekly')).toBe(PACE_WINDOW_7D)
    expect(paceWindowFor('monthly')).toBe('month')
    expect(paceWindowFor('other')).toBeNull()
  })
})
