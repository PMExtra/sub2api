import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { AdminGroup, AdminUser } from '@/types'
import GroupSessionOverridesModal from '../GroupSessionOverridesModal.vue'
import UserSessionStatusModal from '../../user/UserSessionStatusModal.vue'

const mocks = vi.hoisted(() => ({
  getGroupRateMultipliers: vi.fn(), batchSetGroupSessionOverrides: vi.fn(),
  clearGroupSessionOverrides: vi.fn(), getSessionStatus: vi.fn(), showError: vi.fn(), showSuccess: vi.fn()
}))
vi.mock('@/api/admin', () => ({ adminAPI: { groups: mocks, users: mocks } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => mocks }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const global = { stubs: { BaseDialog: { template: '<div><slot /></div>' } } }
async function open() {
  const wrapper = mount(GroupSessionOverridesModal, {
    props: { group: { id: 7, name: 'Test', max_sessions: 4 } as AdminGroup }, global
  })
  await flushPromises()
  return wrapper
}

describe('Claude group sessions', () => {
  beforeEach(() => vi.resetAllMocks())
  it('preserves every unseen override, including zero, ignoring RPM and rate-only rows', async () => {
    const all = Array.from({ length: 55 }, (_, i) => ({ user_id: i + 1, max_sessions_override: i }))
    mocks.getGroupRateMultipliers.mockResolvedValue([...all, { user_id: 60, rpm_override: 5 }])
    const w = await open()
    expect(w.findAll('select')).toHaveLength(55)
    await w.findAll('select')[1].setValue('inherit')
    await w.findAll('select')[2].setValue('unlimited')
    await w.findAll('select')[3].setValue('custom')
    await w.get('input[type=number]').setValue('2147483648')
    expect(w.get('button.btn-primary').attributes('disabled')).toBeDefined()
    await w.get('input[type=number]').setValue('21')
    await w.get('button.btn-primary').trigger('click')
    expect(mocks.batchSetGroupSessionOverrides).toHaveBeenCalledWith(7, [
      all[0], { user_id: 3, max_sessions_override: 0 }, { user_id: 4, max_sessions_override: 21 }, ...all.slice(4)
    ])
  })
  it('prevents replacement after load errors or partial responses', async () => {
    mocks.getGroupRateMultipliers.mockRejectedValueOnce(new Error()).mockResolvedValueOnce({ items: [] })
    const w = await open()
    expect(w.find('fieldset').exists()).toBe(false)
    await w.get('button').trigger('click')
    await flushPromises()
    expect(w.find('fieldset').exists()).toBe(false)
    expect(mocks.clearGroupSessionOverrides).not.toHaveBeenCalled()
  })
  it('only clears the session column on save and keeps failed changes editable', async () => {
    mocks.getGroupRateMultipliers.mockResolvedValue([{ user_id: 9, max_sessions_override: 0 }])
    mocks.clearGroupSessionOverrides.mockRejectedValueOnce(new Error())
    const w = await open()
    await w.get('select').setValue('inherit')
    expect(mocks.clearGroupSessionOverrides).not.toHaveBeenCalled()
    await w.get('button.btn-primary').trigger('click')
    await flushPromises()
    expect(mocks.clearGroupSessionOverrides).toHaveBeenCalledWith(7)
    expect(mocks.showError).toHaveBeenCalled()
    expect(w.emitted('close')).toBeUndefined()
  })
  it('distinguishes disabled, unknown and zero usage', async () => {
    mocks.getSessionStatus.mockResolvedValue([
      { group_id: 1, limit: 0 }, { group_id: 2, limit: 1, usage: null },
      { group_id: 3, limit: 1, usage: { confirmed: 0, reserved: 1, retry_after: 30 } }
    ])
    const w = mount(UserSessionStatusModal, { props: { user: { id: 42 } as AdminUser }, global })
    await flushPromises()
    expect(mocks.getSessionStatus).toHaveBeenCalledWith(42)
    expect(w.text()).toContain('sessions.off')
    expect(w.text()).toContain('sessions.unknown')
    expect(w.findAll('tbody tr')[2].findAll('td').slice(4).map(c => c.text())).toEqual(['0', '1', 'admin.groups.sessions.seconds'])
  })
})
