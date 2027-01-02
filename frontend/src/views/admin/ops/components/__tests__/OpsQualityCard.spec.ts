import { describe, expect, it, vi } from 'vitest'
import { shallowMount } from '@vue/test-utils'
import { Bar } from 'vue-chartjs'
import OpsQualityCard from '../OpsQualityCard.vue'

vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key })
}))

const data = {
  total: 10, degraded: 1, healthy: 3,
  start: '2027-01-01T00:00:00Z', end: '2027-01-01T00:03:00Z', step_seconds: 60,
  history: [{ index: 1, healthy: 2, degraded: 1, failed: 0, inconclusive: 0, new_degraded: 1, passive: 1 }]
}

describe('OpsQualityCard', () => {
  it('uses known outcomes for the ratio and fills gaps between check buckets', () => {
    const view = shallowMount(OpsQualityCard, { props: { data, failed: false, timeRange: 'custom' } })
    expect(view.text()).toContain('25.0%')
    expect(view.getComponent(Bar).props('data').datasets[1].data).toEqual([0, 1, 0])
  })
  it('distinguishes no evidence from zero degradation and fetch errors', async () => {
    const view = shallowMount(OpsQualityCard, {
      props: { data: { ...data, degraded: 0, healthy: 0, history: [] }, failed: false, timeRange: 'custom' }
    })
    expect(view.text()).toContain('—')
    expect(view.text()).toContain('admin.ops.quality.empty')
    await view.setProps({ failed: true, data: null })
    expect(view.get('[role="alert"]').text()).toContain('admin.ops.quality.error')
  })
})
