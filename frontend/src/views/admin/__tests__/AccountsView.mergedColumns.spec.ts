import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import AccountsView from '../AccountsView.vue'
import type { Account } from '@/types'

const { listAccounts, updateAccount } = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  updateAccount: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      update: updateAccount,
      listWithEtag: vi.fn(),
      getBatchTodayStats: vi.fn().mockResolvedValue({ stats: {} }),
      getUpstreamBillingProbeSettings: vi.fn().mockResolvedValue({ enabled: true, interval_minutes: 30 }),
      delete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      toggleSchedulable: vi.fn()
    },
    proxies: { getAllWithCount: vi.fn().mockResolvedValue([]) },
    groups: { getAll: vi.fn().mockResolvedValue([]) },
    settings: { getSettings: vi.fn().mockResolvedValue({}) }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ token: 'test-token', isSimpleMode: false })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

const DataTableStub = {
  props: ['columns'],
  emits: ['sort'],
  template: `
    <div data-test="data-table">
      <span v-for="column in columns" :key="column.key" :data-column="column.key" :data-parts="(column.parts || []).map(p => p.key + (p.sortable ? '*' : '')).join(',')">
        {{ column.sortable ? 'sortable' : 'fixed' }}
      </span>
    </div>
  `
}

function mountView(useRealTable = false) {
  return mount(AccountsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: {
          template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
        },
        DataTable: useRealTable ? false : DataTableStub,
        AccountTableActions: { template: '<div><slot name="after" /></div>' },
        AccountTableFilters: true,
        AccountBulkActionsBar: true,
        Pagination: true,
        ConfirmDialog: true,
        AccountActionMenu: true,
        ImportDataModal: true,
        ReAuthAccountModal: true,
        AccountTestModal: true,
        AccountStatsModal: true,
        ScheduledTestsPanel: true,
        SyncFromCrsModal: true,
        TempUnschedStatusModal: true,
        ErrorPassthroughRulesModal: true,
        TLSFingerprintProfilesModal: true,
        CreateAccountModal: true,
        EditAccountModal: true,
        BulkEditAccountModal: true,
        PlatformTypeBadge: true,
        AccountCapacityCell: true,
        AccountStatusIndicator: true,
        AccountTodayStatsCell: true,
        AccountGroupsCell: true,
        AccountUsageCell: true,
        HelpTooltip: true,
        Icon: true,
        Teleport: true
      }
    }
  })
}


const columnKeys = (wrapper: ReturnType<typeof mountView>) =>
  wrapper.findAll('[data-column]').map((el) => el.attributes('data-column'))

const hideColumns = (keys: string[]) => {
  localStorage.setItem('account-hidden-columns', JSON.stringify(keys))
  localStorage.setItem('account-hidden-columns-version', 'load-factor-hidden-by-default')
}

describe('admin AccountsView merged columns', () => {
  beforeEach(() => {
    localStorage.clear()
    updateAccount.mockReset()
    listAccounts.mockReset().mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
      pages: 0
    })
  })

  it('shows every field as its own column by default and hides load factor', async () => {
    const wrapper = mountView()
    await flushPromises()

    const keys = columnKeys(wrapper)
    expect(keys).toEqual(expect.arrayContaining(['id', 'name', 'capacity', 'status', 'schedulable', 'priority']))
    expect(keys.slice(keys.indexOf('id'), keys.indexOf('id') + 2)).toEqual(['id', 'name'])
    expect(keys.slice(keys.indexOf('last_used_at'), keys.indexOf('last_used_at') + 3)).toEqual([
      'last_used_at', 'expires_at', 'created_at'
    ])
    expect(keys).not.toContain('load_factor')
  })

  it('shows load factor as an unsortable column right after priority once enabled', async () => {
    hideColumns([])

    const wrapper = mountView()
    await flushPromises()

    const keys = columnKeys(wrapper)
    expect(keys.indexOf('load_factor')).toBe(keys.indexOf('priority') + 1)
    expect(wrapper.get('[data-column="load_factor"]').text()).toBe('fixed')
  })

  it('hides load factor once for layouts saved before the column existed', async () => {
    localStorage.setItem('account-hidden-columns', JSON.stringify(['today_stats']))
    localStorage.setItem('account-hidden-columns-version', 'scheduler-score-hidden-by-default')

    const wrapper = mountView()
    await flushPromises()

    expect(columnKeys(wrapper)).not.toContain('load_factor')
    const hidden = JSON.parse(localStorage.getItem('account-hidden-columns') || '[]')
    expect(hidden).toEqual(expect.arrayContaining(['today_stats', 'load_factor']))
    // Already past the scheduler-score migration: do not re-hide a column the user re-enabled.
    expect(hidden).not.toContain('scheduler_score')
    expect(localStorage.getItem('account-hidden-columns-version')).toBe('load-factor-hidden-by-default')
  })

  it('folds merged fields into the predecessor column and keeps per-part sortability', async () => {
    hideColumns([])
    localStorage.setItem('account-merged-columns', JSON.stringify([
      'name', 'status', 'schedulable', 'load_factor', 'expires_at', 'created_at'
    ]))

    const wrapper = mountView()
    await flushPromises()

    const keys = columnKeys(wrapper)
    expect(keys).toEqual(expect.arrayContaining([
      'id+name', 'capacity+status+schedulable', 'priority+load_factor', 'last_used_at+expires_at+created_at'
    ]))
    expect(keys).not.toContain('id')
    expect(keys).not.toContain('status')
    expect(wrapper.get('[data-column="id+name"]').attributes('data-parts')).toBe('id*,name*')
    expect(wrapper.get('[data-column="capacity+status+schedulable"]').attributes('data-parts')).toBe(
      'capacity,status*,schedulable*'
    )
    expect(wrapper.get('[data-column="priority+load_factor"]').attributes('data-parts')).toBe('priority*,load_factor')
    expect(wrapper.get('[data-column="last_used_at+expires_at+created_at"]').attributes('data-parts')).toBe(
      'last_used_at*,expires_at*,created_at*'
    )
  })

  it('treats a merged field as the leading field when the previous field is hidden', async () => {
    hideColumns(['capacity', 'status'])
    localStorage.setItem('account-merged-columns', JSON.stringify(['status', 'schedulable']))

    const wrapper = mountView()
    await flushPromises()

    const keys = columnKeys(wrapper)
    expect(keys).toContain('schedulable')
    expect(keys.some((key) => key.includes('+'))).toBe(false)
  })

  it('starts a new merged column after a hidden middle field', async () => {
    hideColumns(['capacity'])
    localStorage.setItem('account-merged-columns', JSON.stringify(['status', 'schedulable']))

    const wrapper = mountView()
    await flushPromises()

    expect(columnKeys(wrapper)).toContain('status+schedulable')
  })

  it('ignores unknown keys in the saved merge preference', async () => {
    hideColumns([])
    localStorage.setItem('account-merged-columns', JSON.stringify(['notes', 'proxy', 'capacity']))

    const wrapper = mountView()
    await flushPromises()

    expect(columnKeys(wrapper).some((key) => key.includes('+'))).toBe(false)
  })

  it('migrates the legacy ID merge preference to Name, keeping ID first', async () => {
    hideColumns([])
    localStorage.setItem('account-merged-columns', JSON.stringify(['id']))

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.get('[data-column="id+name"]').attributes('data-parts')).toBe('id*,name*')
  })

  it('merges into the nearest visible field of the group when a middle field is hidden', async () => {
    hideColumns(['status'])
    localStorage.setItem('account-merged-columns', JSON.stringify(['schedulable']))

    const wrapper = mountView()
    await flushPromises()

    expect(columnKeys(wrapper)).toContain('capacity+schedulable')
  })

  it('re-attaches a merged field to a middle field that is shown again unmerged', async () => {
    hideColumns([])
    localStorage.setItem('account-merged-columns', JSON.stringify(['schedulable']))

    const wrapper = mountView()
    await flushPromises()

    const keys = columnKeys(wrapper)
    expect(keys).toContain('capacity')
    expect(keys).toContain('status+schedulable')
  })

  it('sorts time columns newest first on the first click', async () => {
    const wrapper = mountView(true)
    await flushPromises()

    await wrapper.get('[data-sort-key="last_used_at"]').trigger('click')
    await flushPromises()
    expect(listAccounts).toHaveBeenLastCalledWith(
      expect.anything(),
      expect.anything(),
      expect.objectContaining({ sort_by: 'last_used_at', sort_order: 'desc' }),
      expect.anything()
    )
    wrapper.unmount()
  })

  it.each([false, true])('edits both fields in sequence with merged columns set to %s', async (merged) => {
    hideColumns([])
    if (merged) localStorage.setItem('account-merged-columns', JSON.stringify(['load_factor']))
    const account = {
      id: 7, name: 'Test account', platform: 'anthropic', type: 'oauth',
      priority: 3, concurrency: 8, status: 'active', last_used_at: '2026-01-01T00:00:00Z'
    } as Account
    listAccounts.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })

    let finishPriorityUpdate!: (account: Account) => void
    updateAccount.mockImplementationOnce(() => new Promise<Account>((resolve) => { finishPriorityUpdate = resolve }))
    updateAccount.mockResolvedValueOnce({ ...account, priority: 4, load_factor: 12 })

    const wrapper = mountView(true)
    await flushPromises()
    const priority = wrapper.get('[data-testid="account-priority-value"]')
    const loadFactor = wrapper.get('[data-testid="account-load-factor-value"]')
    expect(priority.element.closest('td') === loadFactor.element.closest('td')).toBe(merged)
    expect(loadFactor.text()).toBe('8')

    await priority.trigger('click')
    const priorityInput = wrapper.get('[data-testid="account-priority-input"]')
    await priorityInput.setValue('4')
    await priorityInput.trigger('keydown', { key: 'Enter' })
    await loadFactor.trigger('click')
    const loadFactorInput = wrapper.get('[data-testid="account-load-factor-input"]')
    await loadFactorInput.setValue('12')
    await loadFactorInput.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(updateAccount.mock.calls).toEqual([[7, { priority: 4 }]])

    finishPriorityUpdate({ ...account, priority: 4 })
    await flushPromises()
    expect(updateAccount.mock.calls).toEqual([[7, { priority: 4 }], [7, { load_factor: 12 }]])
    expect(wrapper.get('[data-testid="account-priority-value"]').text()).toBe('4')
    expect(wrapper.get('[data-testid="account-load-factor-value"]').text()).toBe('12')

    updateAccount.mockResolvedValueOnce({ ...account, priority: 4 })
    await wrapper.get('[data-testid="account-load-factor-value"]').trigger('click')
    const clearInput = wrapper.get('[data-testid="account-load-factor-input"]')
    await clearInput.setValue('')
    await clearInput.trigger('blur')
    await flushPromises()

    expect(updateAccount).toHaveBeenLastCalledWith(7, { load_factor: 0 })
    expect(wrapper.get('[data-testid="account-load-factor-value"]').text()).toBe('8')
    expect(wrapper.get('[data-testid="account-load-factor-value"]').classes()).toContain('text-gray-400')
    wrapper.unmount()
  })
})
