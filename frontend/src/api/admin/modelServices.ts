import { apiClient } from '../client'
import type { UpstreamModelMetadata } from './accounts'

export type ModelServiceIntegrationStatus = 'integrated' | 'discovered_only'

export interface ModelServiceStatus {
  integration_status: ModelServiceIntegrationStatus
  blocking_reason?: string
}

export interface ModelServiceRow extends ModelServiceStatus {
  account_id: number
  account_name: string
  platform: string
  model_id: string
  hidden: boolean
  enabled: boolean
  service_kinds: string[] | null
  input_modalities: string[] | null
  output_modalities: string[] | null
  declared_endpoints?: string[] | null
  supported_endpoints?: string[] | null
  classification_source: string
  service_statuses?: Record<string, ModelServiceStatus> | null
  synced_at?: string
  metadata: UpstreamModelMetadata
  last_call?: {
    status: 'success' | 'failure'
    at: string
    endpoint: string
    message?: string
    historical: true
  } | null
}

export interface ModelServiceFilters {
  service_kind?: string
  account_id?: number
  group_id?: number
  search?: string
  status?: ModelServiceIntegrationStatus
  include_hidden?: boolean
  page?: number
  page_size?: number
}

export interface ModelServiceListResult {
  items: ModelServiceRow[]
  total: number
  page: number
  page_size: number
  counts: Record<string, number>
}

export async function list(filters: ModelServiceFilters = {}): Promise<ModelServiceListResult> {
  const { data } = await apiClient.get<ModelServiceListResult>('/admin/model-services', {
    params: filters
  })
  return data
}

export async function setEnabled(accountID: number, modelID: string, enabled: boolean): Promise<Pick<ModelServiceRow, 'account_id' | 'model_id' | 'enabled' | 'hidden'>> {
  const { data } = await apiClient.put(`/admin/accounts/${accountID}/model-services`, { model_id: modelID, enabled })
  return data
}

export default { list, setEnabled }
