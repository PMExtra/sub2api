import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import AccountColumnsPanel from '../AccountColumnsPanel.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) })
  }
})

const items = [
  { key: 'id', label: 'ID' },
  { key: 'name', label: 'Name', locked: true },
  { key: 'capacity', label: 'Capacity' },
  { key: 'status', label: 'Status' },
  { key: 'schedulable', label: 'Schedulable' },
  { key: 'scheduler_score', label: 'Score', note: 'Heavy' }
]

const mountPanel = (props: Record<string, unknown> = {}) =>
  mount(AccountColumnsPanel, {
    props: {
      items,
      hiddenKeys: new Set(['status', 'scheduler_score']),
      mergedKeys: new Set(['name', 'schedulable']),
      mergeTargets: { name: 'id', schedulable: 'capacity' },
      preview: [
        { key: 'id+name', label: 'ID · Name', parts: [{ key: 'id', label: 'ID' }, { key: 'name', label: 'Name' }] },
        { key: 'capacity+schedulable', label: 'Capacity · Schedulable', parts: [] }
      ],
      ...props
    },
    global: { stubs: { Teleport: true } },
    attachTo: document.body
  })

const row = (wrapper: ReturnType<typeof mountPanel>, key: string) => wrapper.get(`[data-column-key="${key}"]`)

describe('AccountColumnsPanel', () => {
  it('opens from the trigger and stays open while toggling columns', async () => {
    const wrapper = mountPanel()
    expect(wrapper.find('[data-test="columns-panel"]').exists()).toBe(false)

    await wrapper.get('[data-test="columns-panel-trigger"]').trigger('click')
    expect(wrapper.find('[data-test="columns-panel"]').exists()).toBe(true)

    await row(wrapper, 'capacity').get('input').trigger('change')
    expect(wrapper.emitted('toggle')).toEqual([['capacity']])
    expect(wrapper.find('[data-test="columns-panel"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('indents merged fields and offers merging only where a target exists', async () => {
    const wrapper = mountPanel()
    await wrapper.get('[data-test="columns-panel-trigger"]').trigger('click')

    expect(row(wrapper, 'name').find('[data-indented]').exists()).toBe(true)
    expect(row(wrapper, 'schedulable').find('[data-indented]').exists()).toBe(true)
    expect(row(wrapper, 'capacity').find('[data-indented]').exists()).toBe(false)

    expect(row(wrapper, 'id').find('[data-merge-key]').exists()).toBe(false)
    expect(row(wrapper, 'status').find('[data-merge-key]').exists()).toBe(false)
    const merge = row(wrapper, 'schedulable').get('[data-merge-key]')
    expect(merge.attributes('aria-pressed')).toBe('true')
    expect(merge.attributes('title')).toBe('admin.accounts.columnsPanel.unmerge')

    await merge.trigger('click')
    expect(wrapper.emitted('toggleMerge')).toEqual([['schedulable']])
    wrapper.unmount()
  })

  it('names the target column for an unmerged field', async () => {
    const wrapper = mountPanel({ mergedKeys: new Set() })
    await wrapper.get('[data-test="columns-panel-trigger"]').trigger('click')

    const merge = row(wrapper, 'schedulable').get('[data-merge-key]')
    expect(merge.attributes('aria-pressed')).toBe('false')
    expect(merge.attributes('title')).toBe('admin.accounts.mergeColumnHint:{"name":"Capacity"}')
    expect(row(wrapper, 'schedulable').find('[data-indented]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('locks Name, shows notes, the preview and the visible count, and resets', async () => {
    const wrapper = mountPanel()
    await wrapper.get('[data-test="columns-panel-trigger"]').trigger('click')

    const name = row(wrapper, 'name').get('input')
    expect((name.element as HTMLInputElement).checked).toBe(true)
    expect(name.attributes('disabled')).toBeDefined()
    expect(row(wrapper, 'scheduler_score').text()).toContain('Heavy')
    expect(wrapper.get('[data-test="columns-preview"]').text()).toContain('ID · Name')
    expect(wrapper.get('[data-test="columns-count"]').text()).toContain('"visible":4')

    await wrapper.get('[data-test="columns-reset"]').trigger('click')
    expect(wrapper.emitted('reset')).toHaveLength(1)
    wrapper.unmount()
  })

  it('closes on Escape and on outside clicks', async () => {
    const wrapper = mountPanel()
    await wrapper.get('[data-test="columns-panel-trigger"]').trigger('click')

    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-test="columns-panel"]').exists()).toBe(false)

    await wrapper.get('[data-test="columns-panel-trigger"]').trigger('click')
    document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-test="columns-panel"]').exists()).toBe(false)
    expect(wrapper.emitted('update:open')?.map(([open]) => open)).toEqual([true, false, true, false])
    wrapper.unmount()
  })
})
