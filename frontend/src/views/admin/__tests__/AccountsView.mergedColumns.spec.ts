import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import AccountsView from '../AccountsView.vue'

const { listAccounts } = vi.hoisted(() => ({
  listAccounts: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      listWithEtag: vi.fn(),
      getBatchTodayStats: vi.fn().mockResolvedValue({ stats: {} }),
      getUpstreamBillingProbeSettings: vi.fn().mockResolvedValue({ enabled: true, interval_minutes: 30 }),
      delete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      toggleSchedulable: vi.fn()
    },
    proxies: { getAllWithCount: vi.fn().mockResolvedValue([]) },
    groups: { getAll: vi.fn().mockResolvedValue([]) }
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

function mountView() {
  return mount(AccountsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: {
          template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
        },
        DataTable: DataTableStub,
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
    expect(keys).toEqual(expect.arrayContaining(['name', 'id', 'capacity', 'status', 'schedulable', 'priority']))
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
    localStorage.setItem('account-merged-columns', JSON.stringify(['id', 'status', 'schedulable', 'load_factor']))

    const wrapper = mountView()
    await flushPromises()

    const keys = columnKeys(wrapper)
    expect(keys).toEqual(expect.arrayContaining(['name+id', 'capacity+status+schedulable', 'priority+load_factor']))
    expect(keys).not.toContain('id')
    expect(keys).not.toContain('status')
    expect(wrapper.get('[data-column="name+id"]').attributes('data-parts')).toBe('name*,id*')
    expect(wrapper.get('[data-column="capacity+status+schedulable"]').attributes('data-parts')).toBe(
      'capacity,status*,schedulable*'
    )
    expect(wrapper.get('[data-column="priority+load_factor"]').attributes('data-parts')).toBe('priority*,load_factor')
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
    localStorage.setItem('account-merged-columns', JSON.stringify(['notes', 'proxy', 'name']))

    const wrapper = mountView()
    await flushPromises()

    expect(columnKeys(wrapper).some((key) => key.includes('+'))).toBe(false)
  })
})
