import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import PendingVideos from '../PendingVideos.vue'

const get = vi.hoisted(() => vi.fn())
vi.mock('@/api/client', () => ({ apiClient: { get } }))
vi.mock('@/utils/format', () => ({
  formatDateTime: (date: string) => date,
  formatCostFixed: (amount: number) => String(amount)
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, args?: Record<string, string>) => [key, ...Object.values(args ?? {})].join(' ') })
}))

const row = {
  id: 7, settlement_status: 'pending', request_id: 'grok-video:seedance:abc',
  model: 'seedance', billing_type: 0, frozen_amount: 1.25, wait_seconds: 59,
  created_at: '2026-12-25T00:00:00Z', api_key: { name: 'demo' }
}

describe('pending video usage', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout', 'Date'] })
    get.mockReset()
  })
  afterEach(() => vi.useRealTimers())

  it('shows the server wait time, ticks and refreshes settled usage', async () => {
    get.mockResolvedValueOnce({ data: { items: [row], total: 1 } })
      .mockResolvedValueOnce({ data: { items: [], total: 0 } })
    const wrapper = mount(PendingVideos, { props: { filters: { api_key_id: 3 }, loading: false } })
    await flushPromises()
    expect(get).toHaveBeenCalledWith('/usage', expect.objectContaining({
      params: expect.objectContaining({ pending_videos: true, api_key_id: 3 })
    }))
    expect(wrapper.text()).toContain('usage.pendingVideos.status')
    expect(wrapper.text()).toContain('USD 1.25')
    expect(wrapper.text()).toContain('00:00:59')
    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.text()).toContain('00:01:00')
    await vi.advanceTimersByTimeAsync(9000)
    expect(wrapper.emitted('settled')).toHaveLength(1)
    expect(wrapper.find('section').exists()).toBe(false)
    wrapper.unmount()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('paginates subscription tasks for administrators without displaying a wallet amount', async () => {
    get.mockResolvedValue({ data: { items: [{ ...row, billing_type: 1 }], total: 7 } })
    const wrapper = mount(PendingVideos, { props: { filters: { user_id: 8 }, admin: true, loading: false } })
    await flushPromises()
    expect(wrapper.text()).toContain('usage.pendingVideos.subscription')
    expect(wrapper.text()).not.toContain('USD')
    await wrapper.get('[aria-label="usage.pendingVideos.next"]').trigger('click')
    expect(get).toHaveBeenLastCalledWith('/admin/usage', expect.objectContaining({
      params: expect.objectContaining({ page: 2, user_id: 8 })
    }))
    wrapper.unmount()
  })
})
