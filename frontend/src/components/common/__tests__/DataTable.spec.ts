import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import DataTable from '../DataTable.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key
  })
}))

const stubDesktopMatchMedia = () => {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: true,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn()
    }))
  })
}

const stubMobileMatchMedia = () => {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn()
    }))
  })
}

describe('DataTable', () => {
  beforeEach(() => {
    stubDesktopMatchMedia()
    localStorage.clear()
  })

  describe('header sorting', () => {
    const sortColumns = [
      { key: 'name', label: 'Name', sortable: true },
      { key: 'created_at', label: 'Created', sortable: true, sortFirstOrder: 'desc' as const },
      { key: 'note', label: 'Note' }
    ]
    const sortData = [
      { id: 1, name: 'Beta', created_at: '2026-01-02T00:00:00Z', note: 'b' },
      { id: 2, name: 'Alpha', created_at: '2026-01-01T00:00:00Z', note: 'a' }
    ]
    const mountSortable = (extra: Record<string, unknown> = {}) =>
      mount(DataTable, {
        props: {
          columns: sortColumns,
          data: sortData,
          rowKey: 'id',
          serverSideSort: true,
          defaultSortKey: 'name',
          defaultSortOrder: 'asc',
          ...extra
        },
        slots: {
          'header-name': '<span data-test="custom-name-header">Name</span>',
          'header-extra-created_at': '<button data-test="created-help">?</button>'
        }
      })

    it('shows a single arrow on the active column and reserves no arrow space elsewhere', async () => {
      const wrapper = mountSortable()
      await wrapper.vm.$nextTick()

      const [nameHeader, createdHeader, noteHeader] = wrapper.findAll('th')
      expect(nameHeader.find('[data-test="custom-name-header"]').exists()).toBe(true)
      expect(nameHeader.attributes('aria-sort')).toBe('ascending')
      expect(nameHeader.get('[data-sort-indicator]').attributes('data-sort-indicator')).toBe('asc')
      expect(createdHeader.find('[data-sort-key="created_at"]').exists()).toBe(true)
      expect(createdHeader.find('[data-sort-indicator]').exists()).toBe(false)
      expect(noteHeader.find('button').exists()).toBe(false)
      expect(noteHeader.attributes('aria-sort')).toBeUndefined()
    })

    it('starts a new column with its first order and flips on later clicks', async () => {
      const wrapper = mountSortable()
      await wrapper.vm.$nextTick()
      const created = () => wrapper.get('[data-sort-key="created_at"]')

      expect(created().attributes('title')).toBe('common.sortClickDesc')
      await created().trigger('click')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['created_at', 'desc'])

      expect(created().attributes('title')).toBe('common.sortClickAsc')
      await created().trigger('click')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['created_at', 'asc'])

      expect(created().attributes('title')).toBe('common.sortClickDesc')
      await created().trigger('click')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['created_at', 'desc'])
      expect(wrapper.findAll('th')[0].attributes('aria-sort')).toBe('none')
    })

    it('toggles the default column between its two orders', async () => {
      const wrapper = mountSortable()
      await wrapper.vm.$nextTick()
      const name = () => wrapper.get('[data-sort-key="name"]')

      await name().trigger('click')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['name', 'desc'])
      await name().trigger('click')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['name', 'asc'])
    })

    it('keeps header extras outside the sort button', async () => {
      const wrapper = mountSortable()
      await wrapper.vm.$nextTick()

      const help = wrapper.get('[data-test="created-help"]')
      expect(help.element.closest('[data-sort-key]')).toBeNull()
      await help.trigger('click')
      expect(wrapper.emitted('sort')).toBeUndefined()
    })

    it('sorts client-side data without emitting', async () => {
      const wrapper = mountSortable({ serverSideSort: false })
      await wrapper.vm.$nextTick()

      await wrapper.get('[data-sort-key="created_at"]').trigger('click')
      expect(wrapper.emitted('sort')).toBeUndefined()
      expect(wrapper.findAll('tbody tr')[0].text()).toContain('Beta')
    })

    it('offers a field and direction picker on mobile cards', async () => {
      stubMobileMatchMedia()
      const wrapper = mountSortable()
      await wrapper.vm.$nextTick()

      const picker = wrapper.get('[data-test="mobile-sort"]')
      expect(picker.findAll('option').map((option) => option.attributes('value'))).toEqual(['name', 'created_at'])

      await picker.get('select').setValue('created_at')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['created_at', 'desc'])
      expect(picker.get('[data-test="mobile-sort-order"]').text()).toBe('common.sortDesc')

      await picker.get('[data-test="mobile-sort-order"]').trigger('click')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['created_at', 'asc'])
    })
  })

  it('renders every row with no virtual padding spacer for small datasets (virtualization off)', async () => {
    const data = Array.from({ length: 8 }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data
      }
    })

    await wrapper.vm.$nextTick()

    // Virtualization is OFF for a small list…
    expect((wrapper.vm as any).shouldVirtualize).toBe(false)
    // …every row is in the DOM…
    expect(wrapper.findAll('tbody tr[data-index]')).toHaveLength(data.length)
    // …and there are no aria-hidden virtual padding spacer rows.
    expect(wrapper.findAll('tbody tr[aria-hidden="true"]')).toHaveLength(0)
  })

  it('switches to windowed rendering once row count exceeds virtualizeThreshold', async () => {
    const data = Array.from({ length: 12 }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        virtualizeThreshold: 3
      }
    })

    await wrapper.vm.$nextTick()

    // Virtualization is ON: the mode-switch decision flipped…
    expect((wrapper.vm as any).shouldVirtualize).toBe(true)
    // …and the virtualizer drives off the full row count.
    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    expect(instance.options.count).toBe(data.length)
  })

  it('keys the virtualizer size cache by row identity, not index (avoids stale heights on sort/filter)', async () => {
    const data = Array.from({ length: 12 }, (_, i) => ({ id: 100 + i, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        rowKey: 'id',
        virtualizeThreshold: 3
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    // getItemKey must resolve to the row's stable key (id), not the positional index.
    expect(instance.options.getItemKey(0)).toBe(100)
    expect(instance.options.getItemKey(5)).toBe(105)
  })

  it('clears stale row and element caches when pagination replaces the row ID set', async () => {
    const firstPage = Array.from({ length: 100 }, (_, i) => ({ id: i + 1, name: `First ${i + 1}` }))
    const secondPage = Array.from({ length: 100 }, (_, i) => ({ id: i + 101, name: `Second ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: firstPage,
        rowKey: 'id',
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const firstPageIDs = firstPage.map(row => row.id)
    ;(instance as any).itemSizeCache = new Map(firstPageIDs.map(id => [id, 156]))
    instance.elementsCache.clear()
    for (const id of firstPageIDs) {
      instance.elementsCache.set(id, document.createElement('tr'))
    }
    const measureElementSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    const sizeCache = (instance as any).itemSizeCache as Map<number, number>
    expect(sizeCache.size).toBeLessThanOrEqual(secondPage.length)
    expect(instance.elementsCache.size).toBeLessThanOrEqual(secondPage.length)
    expect(firstPageIDs.some(id => sizeCache.has(id))).toBe(false)
    expect(firstPageIDs.some(id => instance.elementsCache.has(id))).toBe(false)
    expect(measureElementSpy.mock.calls.some(([node]) => node === null)).toBe(true)
  })

  it('clears stale caches when equal-length pages replace rows without stable keys', async () => {
    const firstPage = Array.from({ length: 12 }, (_, i) => ({ name: `First ${i + 1}` }))
    const secondPage = Array.from({ length: 12 }, (_, i) => ({ name: `Second ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: firstPage,
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureElementSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    expect(measureElementSpy.mock.calls.some(([node]) => node === null)).toBe(true)
  })

  it('conservatively clears caches when duplicate row-key multiplicity changes', async () => {
    const firstPage = [
      { id: 1, name: 'First A' },
      { id: 1, name: 'First B' },
      { id: 2, name: 'First C' }
    ]
    const secondPage = [
      { id: 1, name: 'Second A' },
      { id: 2, name: 'Second B' },
      { id: 2, name: 'Second C' }
    ]
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: firstPage,
        rowKey: 'id',
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureElementSpy = vi.spyOn(instance, 'measureElement')

    await wrapper.setProps({ data: secondPage })
    await wrapper.vm.$nextTick()

    expect(measureElementSpy.mock.calls.some(([node]) => node === null)).toBe(true)
  })

  it('preserves cache when rows without stable keys only reorder the same objects', async () => {
    const data = Array.from({ length: 12 }, (_, i) => ({ name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    const measureSpy = vi.spyOn(instance, 'measure')

    await wrapper.setProps({ data: [...data].reverse() })
    await wrapper.vm.$nextTick()

    expect(measureSpy).not.toHaveBeenCalled()
  })

  it('preserves stable row height cache when the same row IDs are only reordered', async () => {
    const data = Array.from({ length: 100 }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` }))
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data,
        rowKey: 'id',
        virtualizeThreshold: 1
      }
    })

    await wrapper.vm.$nextTick()

    const exposed = (wrapper.vm as any).virtualizer
    const instance = exposed?.value ?? exposed
    ;(instance as any).itemSizeCache = new Map(data.map(row => [row.id, 156]))
    const measureSpy = vi.spyOn(instance, 'measure')

    await wrapper.setProps({ data: [...data].reverse() })
    await wrapper.vm.$nextTick()

    const sizeCache = (instance as any).itemSizeCache as Map<number, number>
    expect(measureSpy).not.toHaveBeenCalled()
    expect(sizeCache.size).toBe(100)
  })

  it('emits controlled current-page selection while preserving off-page keys', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: [
          { id: 1, name: 'One' },
          { id: 2, name: 'Two' }
        ],
        rowKey: 'id',
        selectable: true,
        selectedKeys: [99]
      }
    })

    await wrapper.get('[data-test="select-all"]').setValue(true)

    const selectedAll = wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]
    expect(selectedAll).toEqual([99, 1, 2])

    await wrapper.setProps({ selectedKeys: selectedAll as number[] })
    const rowCheckboxes = wrapper.findAll<HTMLInputElement>('[data-test="select-row"]')
    expect(rowCheckboxes.every((checkbox) => checkbox.element.checked)).toBe(true)

    await rowCheckboxes[0].setValue(false)

    expect(wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]).toEqual([99, 2])
    expect(wrapper.emitted('selectionChange')?.at(-1)?.[0]).toEqual([99, 2])
  })

  it('keeps the single usage field shrinkable in a 320px mobile card', () => {
    stubMobileMatchMedia()
    const viewport = document.createElement('div')
    viewport.style.width = '320px'
    document.body.appendChild(viewport)
    const wrapper = mount(DataTable, {
      attachTo: viewport,
      props: {
        columns: [{ key: 'usage', label: 'Usage' }],
        data: [{ id: 1, usage: 'snapshot' }],
        rowKey: 'id'
      },
      slots: {
        'cell-usage': '<div data-test="usage-cell">snapshot</div>'
      }
    })

    expect(viewport.style.width).toBe('320px')
    expect(wrapper.findAll('[data-field="usage"]')).toHaveLength(1)
    expect(wrapper.find('[data-field="ollama_cloud_usage"]').exists()).toBe(false)
    const field = wrapper.get('[data-field="usage"]')
    expect(field.classes()).toContain('min-w-0')
    expect(field.get('div').classes()).toEqual(expect.arrayContaining(['min-w-0', 'max-w-full']))
    expect(wrapper.findAll('[data-test="usage-cell"]')).toHaveLength(1)

    wrapper.unmount()
    viewport.remove()
  })

  it('offers current-page select all in the mobile card layout', async () => {
    stubMobileMatchMedia()
    const wrapper = mount(DataTable, {
      props: {
        columns: [{ key: 'name', label: 'Name' }],
        data: [
          { id: 1, name: 'One' },
          { id: 2, name: 'Two' }
        ],
        rowKey: 'id',
        selectable: true,
        selectedKeys: [99]
      }
    })

    await wrapper.get('[data-test="select-all-mobile"]').setValue(true)

    expect(wrapper.emitted('update:selectedKeys')?.at(-1)?.[0]).toEqual([99, 1, 2])
  })

  it('pins extra leading columns with a measured left offset', async () => {
    const wrapper = mount(DataTable, {
      props: {
        columns: [
          { key: 'select', label: '' },
          { key: 'id', label: 'ID' },
          { key: 'name', label: 'Name' },
          { key: 'status', label: 'Status' }
        ],
        data: [{ id: 1, name: 'Alpha', status: 'ok' }],
        rowKey: 'id',
        stickyLeadingColumns: 2
      }
    })
    await flushPromises()

    const headers = wrapper.findAll('thead th')
    expect(headers[1].classes()).toContain('sticky-col-left-second')
    expect(headers[2].classes()).toContain('sticky-col')
    expect(headers[2].attributes('style')).toContain('left:')
    expect(headers[3].classes()).not.toContain('sticky-col')

    await wrapper.setProps({ stickyLeadingColumns: 1 })
    await flushPromises()
    expect(wrapper.findAll('thead th')[2].classes()).not.toContain('sticky-col')
  })

  describe('merged columns', () => {
    const mergedColumns = [
      {
        key: 'name+id',
        label: 'Name · ID',
        parts: [
          { key: 'name', label: 'Name', sortable: true },
          { key: 'id', label: 'ID', sortable: true },
          { key: 'note', label: 'Note', sortable: false }
        ]
      }
    ]

    it('keeps a single-line header where each sortable part sorts by its own key', async () => {
      const wrapper = mount(DataTable, {
        props: {
          columns: mergedColumns,
          data: [{ id: 1, name: 'Alpha', note: 'x' }],
          rowKey: 'id',
          serverSideSort: true
        }
      })

      const header = wrapper.get('[data-test="merged-header"]')
      expect(header.findAll('[data-sort-key]').map((el) => el.attributes('data-sort-key'))).toEqual(['name', 'id'])
      expect(header.text()).toContain('Note')

      await header.get('[data-sort-key="id"]').trigger('click')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['id', 'asc'])
      expect(header.get('[data-sort-key="id"]').attributes('aria-pressed')).toBe('true')
      expect(wrapper.get('th').attributes('aria-sort')).toBe('ascending')

      await header.get('[data-sort-key="id"]').trigger('click')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['id', 'desc'])

      await header.get('[data-sort-key="name"]').trigger('click')
      expect(wrapper.emitted('sort')?.at(-1)).toEqual(['name', 'asc'])
    })

    it('keeps a persisted sort key that now lives inside a merged column', async () => {
      localStorage.setItem('merged-sort', JSON.stringify({ key: 'id', order: 'desc' }))
      const wrapper = mount(DataTable, {
        props: {
          columns: mergedColumns,
          data: [{ id: 1, name: 'Alpha' }],
          rowKey: 'id',
          serverSideSort: true,
          sortStorageKey: 'merged-sort'
        }
      })
      await wrapper.vm.$nextTick()

      expect(wrapper.get('[data-sort-key="id"]').attributes('aria-pressed')).toBe('true')
      expect(wrapper.get('th').attributes('aria-sort')).toBe('descending')
    })

    it('shows a field icon with the field label before parts that set mergedIcon', () => {
      const wrapper = mount(DataTable, {
        props: {
          columns: [
            {
              key: 'priority+load_factor',
              label: 'Priority · Load',
              parts: [
                { key: 'priority', label: 'Priority', mergedIcon: 'flag' },
                { key: 'load_factor', label: 'Load', mergedIcon: 'scale' },
                { key: 'note', label: 'Note' }
              ]
            }
          ],
          data: [{ id: 1, priority: 3, load_factor: 8, note: 'n' }],
          rowKey: 'id'
        }
      })

      const cell = wrapper.get('[data-test="merged-cell"]')
      const icon = cell.get('[data-field="load_factor"] [data-merged-icon]')
      expect(icon.attributes('data-merged-icon')).toBe('scale')
      expect(icon.attributes('aria-label')).toBe('Load')
      expect(cell.get('[data-field="load_factor"]').text()).toContain('8')
      expect(cell.find('[data-field="note"] [data-merged-icon]').exists()).toBe(false)
    })

    it('renders each part slot stacked in one cell', () => {
      const wrapper = mount(DataTable, {
        props: {
          columns: mergedColumns,
          data: [{ id: 7, name: 'Alpha', note: 'n' }],
          rowKey: 'id'
        },
        slots: {
          'cell-name': '<template #cell-name="{ value }"><b data-test="name">{{ value }}</b></template>',
          'cell-id': '<template #cell-id="{ value }"><i data-test="id">#{{ value }}</i></template>'
        }
      })

      const cell = wrapper.get('[data-test="merged-cell"]')
      expect(cell.findAll('[data-field]').map((el) => el.attributes('data-field'))).toEqual(['name', 'id', 'note'])
      expect(cell.get('[data-test="name"]').text()).toBe('Alpha')
      expect(cell.get('[data-test="id"]').text()).toBe('#7')
      expect(cell.get('[data-field="note"]').text()).toBe('n')
    })

    it('flattens merged columns into separate fields on mobile cards', () => {
      stubMobileMatchMedia()
      const wrapper = mount(DataTable, {
        props: {
          columns: mergedColumns,
          data: [{ id: 7, name: 'Alpha', note: 'n' }],
          rowKey: 'id'
        }
      })

      expect(wrapper.findAll('[data-field]').map((el) => el.attributes('data-field'))).toEqual(['name', 'id', 'note'])
    })
  })
})
