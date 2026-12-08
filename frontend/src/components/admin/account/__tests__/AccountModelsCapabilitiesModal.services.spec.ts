import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi } from 'vitest'
import zh from '@/i18n/locales/zh'
import AccountModelsCapabilitiesModal from '../AccountModelsCapabilitiesModal.vue'
import type { Account } from '@/types'

const { getAccount, getServices } = vi.hoisted(() => ({ getAccount: vi.fn(), getServices: vi.fn() }))
vi.mock('@/api/admin', () => ({
  adminAPI: { accounts: { getById: getAccount, syncUpstreamModels: vi.fn() }, modelServices: { list: getServices } }
}))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: vi.fn(), showWarning: vi.fn(), showError: vi.fn() }) }))

describe('account model capability service details', () => {
  it('shows purpose, output and explicit unsupported status for a dedicated model', async () => {
    const account = {
      id: 7, name: 'Vector source', platform: 'openai', type: 'apikey',
      extra: { upstream_model_metadata: { models: {
        vector: {
          id: 'vector', description: '模型说明第一行\n<script>不执行上游内容</script>', service_kinds: ['embeddings'], input_modalities: ['text'],
          output_modalities: ['embeddings'], declared_endpoints: ['/v1/embeddings'],
          supported_endpoints: []
        }
      } } }
    } as unknown as Account
    getAccount.mockResolvedValue(account)
    getServices.mockResolvedValue({ total: 1, items: [{
      account_id: 7, model_id: 'vector', service_kinds: ['embeddings'],
      input_modalities: ['text'], output_modalities: ['embeddings'],
      declared_endpoints: ['/v1/embeddings'], supported_endpoints: [],
      integration_status: 'discovered_only', metadata: account.extra.upstream_model_metadata.models.vector
    }] })
    const wrapper = mount(AccountModelsCapabilitiesModal, {
      props: { show: true, account },
      global: {
        plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh } })],
        stubs: {
          BaseDialog: defineComponent({ template: '<section><slot /><slot name="footer" /></section>' })
        }
      }
    })
    await flushPromises()
    expect(wrapper.find('tbody td').text()).toContain('模型说明第一行')
    expect(wrapper.find('tbody td').text()).toContain('<script>不执行上游内容</script>')
    expect(wrapper.find('tbody td script').exists()).toBe(false)
    expect(wrapper.text()).toContain('向量')
    expect(wrapper.text()).toContain('输出')
    expect(wrapper.text()).toContain('仅已发现')
    expect(wrapper.text()).toContain('/v1/embeddings')
    wrapper.unmount()
  })
})
