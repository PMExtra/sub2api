import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountSchedulingValueCell from '../AccountSchedulingValueCell.vue'
import type { Account } from '@/types'
import { update } from '@/api/admin/accounts'

vi.mock('@/api/admin/accounts', () => ({ update: vi.fn() }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const account = (overrides: Partial<Account> = {}) => ({
  id: 7, name: 'Claude 1', platform: 'anthropic', type: 'oauth', priority: 3,
  ...overrides,
}) as Account

const mountCell = (value = account(), field: 'priority' | 'load_factor' = 'priority') =>
  mount(AccountSchedulingValueCell, { props: { account: value, field, saveAccount: update } })

beforeEach(() => {
  vi.useFakeTimers()
  vi.mocked(update).mockReset().mockImplementation(async (id, req) => account({ id, ...req, load_factor: req.load_factor || undefined }))
})
afterEach(() => {
  vi.useRealTimers()
})

describe('priority', () => {
  it('batches rapid +/- clicks into a single priority-only update', async () => {
    const wrapper = mountCell()
    await wrapper.get('[data-testid="account-priority-increment"]').trigger('click')
    await wrapper.get('[data-testid="account-priority-increment"]').trigger('click')
    await wrapper.get('[data-testid="account-priority-decrement"]').trigger('click')
    expect(wrapper.get('[data-testid="account-priority-value"]').text()).toBe('4')
    expect(update).not.toHaveBeenCalled()

    await vi.runAllTimersAsync()
    await flushPromises()

    expect(update).toHaveBeenCalledTimes(1)
    expect(update).toHaveBeenCalledWith(7, { priority: 4 })
    expect(wrapper.emitted('updated')?.[0]?.[0]).toMatchObject({ id: 7, priority: 4 })
  })

  it('does not go below 1', async () => {
    const wrapper = mountCell(account({ priority: 1 }))
    const dec = wrapper.get('[data-testid="account-priority-decrement"]')
    expect(dec.attributes('disabled')).toBeDefined()
    // 到达下限时按钮仍应随悬停显隐，而不是常驻半透明
    expect(dec.classes()).toContain('opacity-0')
    expect(dec.classes().some(c => c.startsWith('disabled:opacity'))).toBe(false)
    await dec.trigger('click')
    await vi.runAllTimersAsync()
    expect(update).not.toHaveBeenCalled()
  })

  it('saves a typed value on Enter and ignores unchanged input', async () => {
    const wrapper = mountCell()
    await wrapper.get('[data-testid="account-priority-value"]').trigger('click')
    const input = wrapper.get('[data-testid="account-priority-input"]')
    await input.setValue('12')
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(update).toHaveBeenCalledWith(7, { priority: 12 })

    vi.mocked(update).mockClear()
    await wrapper.setProps({ account: account({ priority: 12 }) })
    await wrapper.get('[data-testid="account-priority-value"]').trigger('click')
    await wrapper.get('[data-testid="account-priority-input"]').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(update).not.toHaveBeenCalled()
  })

  it('Escape cancels typing without saving', async () => {
    const wrapper = mountCell()
    await wrapper.get('[data-testid="account-priority-value"]').trigger('click')
    const input = wrapper.get('[data-testid="account-priority-input"]')
    await input.setValue('50')
    await input.trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(update).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="account-priority-value"]').text()).toBe('3')
  })

  it('reverts and emits an error when the update fails', async () => {
    vi.mocked(update).mockRejectedValueOnce(new Error('boom'))
    const wrapper = mountCell()
    await wrapper.get('[data-testid="account-priority-increment"]').trigger('click')
    await vi.runAllTimersAsync()
    await flushPromises()
    expect(wrapper.get('[data-testid="account-priority-value"]').text()).toBe('3')
    expect(wrapper.emitted('error')).toHaveLength(1)
    expect(wrapper.emitted('updated')).toBeUndefined()
  })
})

describe('load factor', () => {
  const value = '[data-testid="account-load-factor-value"]'
  const input = '[data-testid="account-load-factor-input"]'
  const increment = '[data-testid="account-load-factor-increment"]'
  const decrement = '[data-testid="account-load-factor-decrement"]'

  it('shows the automatic value and batches steps from that value', async () => {
    const wrapper = mountCell(account({ concurrency: 8 }), 'load_factor')
    expect(wrapper.get(value).text()).toBe('8')
    expect(wrapper.get(value).classes()).toContain('text-gray-400')
    await wrapper.get(increment).trigger('click')
    await wrapper.get(increment).trigger('click')
    await wrapper.get(decrement).trigger('click')
    expect(wrapper.get(value).text()).toBe('9')
    expect(update).not.toHaveBeenCalled()

    await vi.runAllTimersAsync()
    expect(vi.mocked(update).mock.calls).toEqual([[7, { load_factor: 9 }]])
  })

  it.each(['', '0'])('restores automatic calculation on blur for %j', async (text) => {
    const wrapper = mountCell(account({ concurrency: 0, load_factor: 6 }), 'load_factor')
    await wrapper.get(value).trigger('click')
    await wrapper.get(input).setValue(text)
    await wrapper.get(input).trigger('blur')
    await flushPromises()

    expect(vi.mocked(update).mock.calls).toEqual([[7, { load_factor: 0 }]])
    expect(wrapper.get(value).text()).toBe('1')
    expect(wrapper.get(value).classes()).toContain('text-gray-400')
  })

  it.each(['-1', '1.5', '10001'])('rejects %s and restores the saved value', async (text) => {
    const wrapper = mountCell(account({ load_factor: 6 }), 'load_factor')
    await wrapper.get(value).trigger('click')
    await wrapper.get(input).setValue(text)
    await wrapper.get(input).trigger('keydown', { key: 'Enter' })

    expect(update).not.toHaveBeenCalled()
    expect(wrapper.get(value).text()).toBe('6')
    expect(wrapper.emitted('error')).toEqual([['admin.accounts.loadFactorQuick.invalid']])
  })

  it('saves the upper bound and disables increments there', async () => {
    const wrapper = mountCell(account({ load_factor: 6 }), 'load_factor')
    await wrapper.get(value).trigger('click')
    await wrapper.get(input).setValue('10000')
    await wrapper.get(input).trigger('keydown', { key: 'Enter' })
    await flushPromises()

    expect(vi.mocked(update).mock.calls).toEqual([[7, { load_factor: 10000 }]])
    expect(wrapper.get(increment).attributes('disabled')).toBeDefined()
  })

  it('cancels an edit and falls back to the automatic value on a save error', async () => {
    vi.mocked(update).mockRejectedValueOnce(new Error('boom'))
    const wrapper = mountCell(account({ concurrency: 8 }), 'load_factor')
    await wrapper.get(value).trigger('click')
    await wrapper.get(input).setValue('15')
    await wrapper.get(input).trigger('keydown', { key: 'Escape' })
    expect(update).not.toHaveBeenCalled()
    expect(wrapper.get(value).text()).toBe('8')

    await wrapper.get(increment).trigger('click')
    await vi.runAllTimersAsync()
    expect(wrapper.get(value).text()).toBe('8')
    expect(wrapper.emitted('error')).toHaveLength(1)
  })
})
