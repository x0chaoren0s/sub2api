import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import zh from '@/i18n/locales/zh'
import ModelServicesView from '@/views/admin/ModelServicesView.vue'
import Pagination from '@/components/common/Pagination.vue'

const { list, getGroups, sync, getAccount, getProxies, getAccounts, setEnabled } = vi.hoisted(() => ({
  list: vi.fn(), getGroups: vi.fn(), sync: vi.fn(), getAccount: vi.fn(), getProxies: vi.fn(), getAccounts: vi.fn(), setEnabled: vi.fn()
}))
vi.mock('@/api/admin', () => ({
  adminAPI: {
    modelServices: { list, setEnabled }, groups: { getAllIncludingInactive: getGroups },
    accounts: { syncUpstreamModels: sync, getById: getAccount, list: getAccounts },
    proxies: { getAll: getProxies }
  }
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess: vi.fn(), showError: vi.fn(), showWarning: vi.fn() })
}))

function service(accountID: number, overrides: Record<string, unknown> = {}) {
  return {
    account_id: accountID, account_name: `Source ${accountID}`, platform: 'openai', model_id: 'vector',
    service_kinds: ['embeddings'], input_modalities: ['text'], output_modalities: ['embeddings'],
    declared_endpoints: ['/v1/embeddings'], supported_endpoints: [],
    classification_source: 'upstream', integration_status: 'discovered_only',
    hidden: false, enabled: true,
    blocking_reason: 'endpoint_not_integrated', synced_at: '2026-11-28T00:00:00Z',
    metadata: { id: 'vector', pricing_labels: ['免费'], max_input_tokens: 8192 },
    ...overrides
  }
}

async function mountView(path = '/admin/model-services') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/admin/model-services/:kind?', component: ModelServicesView },
      { path: '/admin/accounts', component: { template: '<div />' } }
    ]
  })
  await router.push(path)
  const wrapper = mount(ModelServicesView, {
    global: {
      plugins: [router, createI18n({ legacy: false, locale: 'zh', messages: { zh } })],
      stubs: {
        AppLayout: defineComponent({ template: '<main><slot /></main>' }),
        Select: defineComponent({
          name: 'AccountSelect', props: ['modelValue', 'options'], emits: ['update:modelValue', 'search'],
          template: '<select name="account_id" :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="option in options" :key="option.value" :value="option.value">{{ option.label }}</option></select>'
        }),
        EditAccountModal: defineComponent({
          props: ['show', 'account'], template: '<div v-if="show" data-testid="editor">{{ account?.name }}</div>'
        })
      }
    }
  })
  await flushPromises()
  return { wrapper, router }
}

describe('ModelServicesView', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    list.mockResolvedValue({ items: [service(7), service(8)], total: 2, page: 1, page_size: 20, counts: { embeddings: 2 } })
    getGroups.mockResolvedValue([{ id: 3, name: 'Vectors' }])
    sync.mockResolvedValue({ models: ['vector'] })
    getProxies.mockResolvedValue([])
    getAccount.mockResolvedValue({ id: 7, name: 'Source 7', platform: 'openai', type: 'apikey' })
    getAccounts.mockResolvedValue({ items: [{ id: 7, name: 'Source 7' }, { id: 8, name: 'Source 8' }], total: 2 })
    setEnabled.mockResolvedValue({ account_id: 7, model_id: 'vector', enabled: false, hidden: true })
  })

  it.each([
    ['images', 'Cloudflare'],
    ['tts', 'Edge TTS']
  ])('offers a real configuration entry for empty %s catalogs', async (kind, label) => {
    list.mockResolvedValue({ items: [], total: 0, counts: {}, page: 1, page_size: 20 })
    const { wrapper } = await mountView(`/admin/model-services/${kind}`)
    expect(wrapper.text()).toContain(label)
    const link = wrapper.findAll('a').find(candidate => candidate.text().includes(label))
    expect(link?.attributes('href')).toBe('/admin/accounts')
    expect(wrapper.findAll('tbody tr')).toHaveLength(0)
    expect(sync).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shows all categories and separate account rows without automatically probing upstream', async () => {
    const { wrapper } = await mountView()
    const links = wrapper.findAll('a').map(link => link.attributes('href'))
    for (const kind of ['chat', 'embeddings', 'rerank', 'images', 'videos', 'tts', 'stt', 'audio', 'decisions', 'extractions', 'search', 'fetch', 'systemone', 'unknown']) {
      expect(links).toContain(`/admin/model-services/${kind}`)
    }
    expect(wrapper.findAll('tbody tr')).toHaveLength(2)
    expect(wrapper.text()).toContain('Source 7')
    expect(wrapper.text()).toContain('Source 8')
    expect(wrapper.text()).toContain('未验证')
    expect(wrapper.text()).toContain('仅已发现')
    expect(wrapper.text()).toContain('/v1/embeddings')
    expect(wrapper.text()).toContain('8192')
    expect(sync).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('loads the route category and filter changes, and refreshes only the selected source', async () => {
    const { wrapper } = await mountView('/admin/model-services/embeddings')
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ service_kind: 'embeddings', page: 1 }))
    await wrapper.get('input[name="search"]').setValue('vector')
    await wrapper.get('select[name="account_id"]').setValue('7')
    await wrapper.get('select[name="group_id"]').setValue('3')
    await wrapper.get('select[name="status"]').setValue('discovered_only')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({
      search: 'vector', account_id: 7, group_id: 3, status: 'discovered_only', page: 1
    }))
    await wrapper.findAll('tbody button').find(button => button.text().includes('同步模型'))!.trigger('click')
    await flushPromises()
    expect(sync).toHaveBeenCalledTimes(1)
    expect(sync).toHaveBeenCalledWith(7)
    wrapper.unmount()
  })

  it('offers named source accounts and searches accounts beyond the current model page', async () => {
    const { wrapper } = await mountView('/admin/model-services/images')
    expect(getAccounts).toHaveBeenCalledWith(1, 50, expect.objectContaining({ lite: 'true' }))
    expect(wrapper.get('select[name="account_id"]').text()).toContain('Source 7 (#7)')
    getAccounts.mockResolvedValueOnce({ items: [{ id: 91, name: 'Remote account' }], total: 1 })
    wrapper.findComponent({ name: 'AccountSelect' }).vm.$emit('search', 'Remote')
    await flushPromises()
    expect(getAccounts).toHaveBeenLastCalledWith(1, 50, expect.objectContaining({ search: 'Remote', lite: 'true' }))
    await wrapper.get('select[name="account_id"]').setValue('91')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ account_id: 91, service_kind: 'images' }))
    wrapper.unmount()
  })

  it('hides only the selected account model and lets the administrator reveal and enable it again', async () => {
    const { wrapper } = await mountView('/admin/model-services/embeddings')
    list.mockResolvedValueOnce({ items: [service(8)], total: 1, counts: { embeddings: 1 }, page: 1, page_size: 20 })
    const hide = wrapper.findAll('tbody tr')[0].findAll('button').find(button => button.text() === '隐藏')!
    expect(hide).toBeDefined()
    await hide.trigger('click')
    await flushPromises()
    expect(setEnabled).toHaveBeenCalledWith(7, 'vector', false)
    expect(wrapper.findAll('tbody tr')).toHaveLength(1)
    expect(wrapper.get('tbody tr').text()).toContain('Source 8')
    list.mockResolvedValueOnce({ items: [service(7, { hidden: true, enabled: false, blocking_reason: 'model_disabled' })], total: 1, counts: { embeddings: 1 }, page: 1, page_size: 20 })
    await wrapper.get('input[name="include_hidden"]').setValue(true)
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ include_hidden: true, page: 1 }))
    await wrapper.findAll('tbody button').find(button => button.text() === '启用')!.trigger('click')
    await flushPromises()
    expect(setEnabled).toHaveBeenLastCalledWith(7, 'vector', true)
    wrapper.unmount()
  })

  it('allows an explicit whitelist enable and preserves the row when saving fails', async () => {
    list.mockResolvedValue({ items: [service(7, { enabled: false, blocking_reason: 'model_not_allowed' })], total: 1, counts: {}, page: 1, page_size: 20 })
    setEnabled.mockRejectedValueOnce({ message: 'Unable to save model state' })
    const { wrapper } = await mountView()
    await wrapper.findAll('tbody button').find(button => button.text() === '启用')!.trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('Unable to save model state')
    expect(wrapper.findAll('tbody tr')).toHaveLength(1)
    expect(sync).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each([
    { action: '隐藏', enabled: false },
    { action: '启用', enabled: true }
  ])('keeps the table, current page and filters while $action updates in the background', async ({ action, enabled }) => {
    const selected = service(7, { hidden: enabled, enabled: !enabled })
    const remaining = service(7, { model_id: 'vector-other' })
    list.mockResolvedValue({ items: [selected, remaining], total: 45, counts: { embeddings: 45 }, page: 2, page_size: 20 })
    const { wrapper } = await mountView('/admin/model-services/embeddings')
    if (enabled) await wrapper.get('input[name="include_hidden"]').setValue(true)
    await wrapper.get('input[name="search"]').setValue('vector')
    await wrapper.get('select[name="account_id"]').setValue('7')
    await wrapper.get('select[name="group_id"]').setValue('3')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    wrapper.getComponent(Pagination).vm.$emit('update:page', 2)
    await flushPromises()
    const table = wrapper.get('table').element
    const remainingRow = wrapper.findAll('tbody tr')[1].element
    let finishRefresh!: (result: unknown) => void
    list.mockReturnValueOnce(new Promise(resolve => { finishRefresh = resolve }))
    const button = wrapper.findAll('tbody tr')[0].findAll('button').find(candidate => candidate.text() === action)!
    await button.trigger('click')
    await flushPromises()

    expect(wrapper.find('table').exists()).toBe(true)
    expect(wrapper.get('table').element).toBe(table)
    expect(wrapper.findAll('tbody tr')[1].element).toBe(remainingRow)
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({
      service_kind: 'embeddings', account_id: 7, group_id: 3, search: 'vector', page: 2,
      include_hidden: enabled || undefined
    }))
    finishRefresh({
      items: enabled ? [service(7), remaining] : [remaining], total: 44,
      counts: { embeddings: 44 }, page: 2, page_size: 20
    })
    await flushPromises()
    expect(wrapper.get('table').element).toBe(table)
    expect(wrapper.findAll('tbody tr').find(row => row.text().includes('vector-other'))!.element).toBe(remainingRow)
    expect(wrapper.getComponent(Pagination).props('page')).toBe(2)
    expect(setEnabled).toHaveBeenCalledWith(7, 'vector', enabled)
    wrapper.unmount()
  })

  it('retains the browsing table when the background update fails after saving', async () => {
    const { wrapper } = await mountView()
    const table = wrapper.get('table').element
    list.mockRejectedValueOnce({ message: 'snapshot unavailable' })
    await wrapper.findAll('tbody button').find(button => button.text() === '隐藏')!.trigger('click')
    await flushPromises()
    expect(wrapper.find('table').exists()).toBe(true)
    expect(wrapper.get('table').element).toBe(table)
    expect(wrapper.findAll('tbody tr')).toHaveLength(2)
    expect(wrapper.get('[role="alert"]').text()).toContain('snapshot unavailable')
    wrapper.unmount()
  })

  it('uses the nearest valid page only when hiding the final item empties the last page', async () => {
    list.mockResolvedValue({ items: [service(7)], total: 41, counts: { embeddings: 41 }, page: 3, page_size: 20 })
    const { wrapper } = await mountView()
    wrapper.getComponent(Pagination).vm.$emit('update:page', 3)
    await flushPromises()
    const table = wrapper.get('table').element
    list.mockResolvedValueOnce({ items: [], total: 40, counts: { embeddings: 40 }, page: 3, page_size: 20 })
    list.mockResolvedValueOnce({ items: [service(8)], total: 40, counts: { embeddings: 40 }, page: 2, page_size: 20 })
    await wrapper.findAll('tbody button').find(button => button.text() === '隐藏')!.trigger('click')
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2 }))
    expect(wrapper.getComponent(Pagination).props('page')).toBe(2)
    expect(wrapper.get('table').element).toBe(table)
    expect(wrapper.get('tbody').text()).toContain('Source 8')
    wrapper.unmount()
  })

  it('distinguishes observed historical results, unknown endpoints and empty catalogs', async () => {
    list.mockResolvedValueOnce({
      items: [service(7, {
        supported_endpoints: null, input_modalities: null, output_modalities: null,
        last_call: { status: 'failure', at: '2026-11-28T08:00:00Z', endpoint: '/v1/embeddings', message: 'quota exhausted', historical: true }
      })], total: 1, page: 1, page_size: 20, counts: { embeddings: 1 }
    })
    const { wrapper } = await mountView()
    expect(wrapper.text()).toContain('历史调用失败')
    expect(wrapper.text()).toContain('quota exhausted')
    expect(wrapper.text()).toContain('未声明')
    list.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, counts: {} })
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.findAll('tbody tr')).toHaveLength(0)
    expect(wrapper.text()).toContain('暂无匹配的模型服务')
    wrapper.unmount()
  })

  it('opens the existing account editor only after an explicit action and keeps errors visible', async () => {
    const { wrapper } = await mountView()
    expect(getAccount).not.toHaveBeenCalled()
    await wrapper.findAll('tbody button').find(button => button.text().includes('编辑账号'))!.trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="editor"]').text()).toBe('Source 7')
    list.mockRejectedValueOnce({ message: 'snapshot unavailable' })
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('snapshot unavailable')
    wrapper.unmount()
  })

  it('marks the integration status of each purpose independently in the overview', async () => {
    list.mockResolvedValueOnce({
      items: [service(7, {
        service_kinds: ['chat', 'audio'], integration_status: 'integrated', blocking_reason: '',
        supported_endpoints: ['/v1/chat/completions'],
        service_statuses: {
          chat: { integration_status: 'integrated' },
          audio: { integration_status: 'discovered_only', blocking_reason: 'endpoint_not_integrated' }
        }
      })], total: 1, page: 1, page_size: 20, counts: { chat: 1, audio: 1 }
    })
    const { wrapper } = await mountView()
    const row = wrapper.get('tbody tr')
    expect(row.text().replace(/\s+/g, ' ')).toContain('对话 · 已接入')
    expect(row.text().replace(/\s+/g, ' ')).toContain('其他音频 · 仅已发现')
    expect(row.text()).toContain('该端点尚未接入')
    wrapper.unmount()
  })

  it('rejects an unknown category without making a listing request', async () => {
    const { wrapper } = await mountView('/admin/model-services/not-a-kind')
    expect(list).not.toHaveBeenCalled()
    expect(wrapper.get('[role="alert"]').text()).toContain('未知模型用途')
    wrapper.unmount()
  })

  it('keeps a newer category response when an earlier request resolves late', async () => {
    let resolveOld!: (result: unknown) => void
    list.mockReturnValueOnce(new Promise(resolve => { resolveOld = resolve }))
    const { wrapper, router } = await mountView()
    list.mockResolvedValueOnce({
      items: [service(9, { model_id: 'new-vector' })], total: 1, counts: { embeddings: 1 }, page: 1, page_size: 20
    })
    await router.push('/admin/model-services/embeddings')
    await flushPromises()
    resolveOld({ items: [service(7)], total: 1, counts: {}, page: 1, page_size: 20 })
    await flushPromises()
    expect(wrapper.get('tbody').text()).toContain('new-vector')
    expect(wrapper.get('tbody').text()).not.toContain('Source 7')
    wrapper.unmount()
  })
})
