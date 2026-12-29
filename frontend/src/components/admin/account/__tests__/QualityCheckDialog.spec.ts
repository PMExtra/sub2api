import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, shallowMount } from '@vue/test-utils'
import QualityCheckDialog from '../QualityCheckDialog.vue'
import { supportsQuality } from '../qualityCheck'
import type { AccountListItem } from '@/types'

const checkQuality = vi.hoisted(() => vi.fn())
vi.mock('@/api/admin', () => ({ adminAPI: { accounts: { checkQuality } } }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key })
}))
enableAutoUnmount(afterEach)
afterEach(() => vi.resetAllMocks())

function openDialog() {
  return shallowMount(QualityCheckDialog, {
    props: {
      targets: Array.from({ length: 6 }, (_, id) => ({ id, unsupported: id === 0 }))
    },
    global: { stubs: { BaseDialog: { template: '<div><slot /></div>' } } }
  })
}

describe('OpenAI degradation checks', () => {
  it('only offers checks for eligible accounts', () => {
    const account = { platform: 'openai', type: 'oauth' } as AccountListItem
    expect(supportsQuality(account)).toBe(true)
    expect(supportsQuality({ ...account, type: 'setup-token' })).toBe(true)
    expect(supportsQuality({ ...account, type: 'apikey' })).toBe(false)
    expect(supportsQuality({ ...account, platform: 'anthropic' })).toBe(false)
    expect(supportsQuality({ ...account, parent_account_id: 42 })).toBe(false)
    expect(supportsQuality({ ...account, extra: { synthetic_ui_test: true } })).toBe(false)
  })

  it('limits concurrency and continues after individual failures', async () => {
    let finish!: () => void
    const gate = new Promise<void>(resolve => { finish = resolve })
    checkQuality.mockImplementation(async (id: number) => {
      await gate
      if (id === 2) throw new Error('busy')
      return {
        status: 'degraded', top_p: 0.98, audio: 'unsupported',
        checked_at: '2026-12-29T12:00:00Z', latency_ms: 10
      }
    })
    const wrapper = openDialog()
    expect(checkQuality).not.toHaveBeenCalled()
    await wrapper.get('button').trigger('click')
    expect(checkQuality).toHaveBeenCalledTimes(4)
    finish()
    await flushPromises()
    expect(checkQuality.mock.calls.map(args => args[0])).toEqual([1, 2, 3, 4, 5])
    expect(wrapper.text()).toContain('admin.quality.skipped')
    expect(wrapper.text()).toContain('admin.quality.failed')
    expect(wrapper.text()).toContain('admin.quality.degraded')
    expect(wrapper.text()).toContain('top_p 0.98')
    expect(wrapper.text()).toContain('admin.quality.audio.unsupported')
  })

  it('skips accounts that lost eligibility and excludes them from retries', async () => {
    checkQuality.mockImplementation(async (id: number) => {
      if (id === 2) throw { reason: 'QUALITY_UNSUPPORTED' }
      return { status: 'healthy', checked_at: '2026-12-29T12:00:00Z', latency_ms: 10 }
    })
    const wrapper = openDialog()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.text().match(/admin\.quality\.skipped/g)).toHaveLength(2)
    expect(wrapper.text()).not.toContain('admin.quality.failed')
    checkQuality.mockClear()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(checkQuality.mock.calls.map(args => args[0])).toEqual([1, 3, 4, 5])
  })

  it('stops queued work when closed', async () => {
    checkQuality.mockImplementation((_id: number, signal: AbortSignal) =>
      new Promise((_, reject) => signal.addEventListener('abort', () => reject(new Error('aborted'))))
    )
    const wrapper = openDialog()
    await wrapper.get('button').trigger('click')
    wrapper.unmount()
    await flushPromises()
    expect(checkQuality).toHaveBeenCalledTimes(4)
    expect(checkQuality.mock.calls.every(args => args[1].aborted)).toBe(true)
  })
})
