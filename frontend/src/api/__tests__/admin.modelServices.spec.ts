import type { AxiosAdapter } from 'axios'
import { afterEach, describe, expect, it } from 'vitest'
import { apiClient } from '@/api/client'
import { adminAPI } from '@/api/admin'

const originalAdapter = apiClient.defaults.adapter
afterEach(() => { apiClient.defaults.adapter = originalAdapter })

describe('admin model service listing', () => {
  it('saves a single account model state without sending credentials', async () => {
    apiClient.defaults.adapter = async config => {
      expect(config.url).toBe('/admin/accounts/7/model-services')
      expect(config.method).toBe('put')
      expect(JSON.parse(config.data)).toEqual({ model_id: 'vendor/vector', enabled: false })
      return { config, status: 200, statusText: 'OK', headers: {}, data: { code: 0, data: { account_id: 7, model_id: 'vendor/vector', enabled: false, hidden: true } } }
    }
    const result = await adminAPI.modelServices.setEnabled(7, 'vendor/vector', false)
    expect(result.hidden).toBe(true)
  })
  it('sends snapshot filters and retains empty supported endpoints through the standard envelope', async () => {
    const adapter: AxiosAdapter = async config => {
      expect(config.url).toBe('/admin/model-services')
      expect(config.method).toBe('get')
      expect(config.params).toMatchObject({
        service_kind: 'embeddings', account_id: 7, group_id: 3,
        search: 'vector', status: 'discovered_only', page: 2, page_size: 20
      })
      return {
        config, status: 200, statusText: 'OK', headers: {},
        data: { code: 0, data: {
          items: [{
            account_id: 7, account_name: 'Source', platform: 'openai', model_id: 'vector',
            service_kinds: ['embeddings'], input_modalities: ['text'],
            output_modalities: ['embeddings'], declared_endpoints: ['/v1/embeddings'],
            supported_endpoints: [], classification_source: 'upstream',
            integration_status: 'discovered_only', blocking_reason: 'endpoint_not_integrated',
            synced_at: '2026-11-28T00:00:00Z', metadata: { id: 'vector' }
          }],
          total: 21, page: 2, page_size: 20, counts: { embeddings: 21 }
        } }
      }
    }
    apiClient.defaults.adapter = adapter
    const result = await adminAPI.modelServices.list({
      service_kind: 'embeddings', account_id: 7, group_id: 3,
      search: 'vector', status: 'discovered_only', page: 2, page_size: 20
    })
    expect(result.total).toBe(21)
    expect(result.items[0].supported_endpoints).toEqual([])
    expect(result.items[0].last_call).toBeUndefined()
    expect(result.counts).toEqual({ embeddings: 21 })
  })
})
