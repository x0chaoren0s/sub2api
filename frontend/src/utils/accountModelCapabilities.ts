import type { UpstreamModelMetadata } from '@/api/admin/accounts'
import type { ModelServiceRow } from '@/api/admin/modelServices'

export interface UpstreamModelMetadataSnapshot {
  source?: string
  synced_at?: string
  models?: Record<string, UpstreamModelMetadata>
  catalog_model_ids?: string[]
}

export interface AccountModelCapabilityRow {
  id: string
  displayName?: string
  description?: string
  upstreamId?: string
  creditMultiplier?: string
  pricingLabels: string[]
  reasoning?: boolean
  defaultReasoningLevel?: string
  reasoningLevels: string[]
  inputModalities: string[]
  outputModalities: string[]
  serviceKinds: string[]
  declaredEndpoints?: string[]
  supportedEndpoints?: string[]
  classificationSource?: string
  integrationStatus: 'integrated' | 'discovered_only' | 'unverified'
  blockingReason?: string
  contextWindow?: number
  maxContextWindow?: number
  maxInputTokens?: number
  maxOutputTokens?: number
  hasMetadata: boolean
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null
}

function asString(value: unknown): string | undefined {
  return typeof value === 'string' && value.trim() ? value.trim() : undefined
}

function asNumber(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : undefined
}

function asBoolean(value: unknown): boolean | undefined {
  return typeof value === 'boolean' ? value : undefined
}

function asStringList(value: unknown): string[] {
  if (!Array.isArray(value)) return []
  return value
    .map((item) => (typeof item === 'string' ? item.trim() : ''))
    .filter(Boolean)
}

export function parseUpstreamModelMetadataSnapshot(extra: unknown): UpstreamModelMetadataSnapshot | null {
  const record = asRecord(extra)
  const raw = record?.upstream_model_metadata
  const snapshot = asRecord(raw)
  if (!snapshot) return null
  const catalogModelIDs = Array.isArray(snapshot.catalog_model_ids)
    ? asStringList(snapshot.catalog_model_ids)
    : undefined
  const modelsRaw = asRecord(snapshot.models) ?? {}

  const models: Record<string, UpstreamModelMetadata> = {}
  for (const [id, entry] of Object.entries(modelsRaw)) {
    const model = asRecord(entry)
    if (!model) continue
    models[id] = {
      id: asString(model.id) || id,
      credit_multiplier: asString(model.credit_multiplier),
      pricing_labels: asStringList(model.pricing_labels),
      display_name: asString(model.display_name),
      description: asString(model.description),
      reasoning: asBoolean(model.reasoning),
      default_reasoning_level: asString(model.default_reasoning_level),
      supported_reasoning_levels: asStringList(model.supported_reasoning_levels),
      input_modalities: asStringList(model.input_modalities),
      output_modalities: asStringList(model.output_modalities),
      service_kinds: asStringList(model.service_kinds),
      declared_endpoints: Array.isArray(model.declared_endpoints) ? asStringList(model.declared_endpoints) : undefined,
      supported_endpoints: Array.isArray(model.supported_endpoints) ? asStringList(model.supported_endpoints) : undefined,
      classification_source: asString(model.classification_source),
      context_window: asNumber(model.context_window),
      max_context_window: asNumber(model.max_context_window),
      max_input_tokens: asNumber(model.max_input_tokens),
      max_output_tokens: asNumber(model.max_output_tokens),
    }
  }
  if (Object.keys(models).length === 0 && catalogModelIDs === undefined) return null
  return {
    source: asString(snapshot.source),
    synced_at: asString(snapshot.synced_at),
    models,
    catalog_model_ids: catalogModelIDs,
  }
}

export function parseModelMapping(credentials: unknown): Record<string, string> {
  const record = asRecord(credentials)
  const mapping = asRecord(record?.model_mapping)
  if (!mapping) return {}
  const out: Record<string, string> = {}
  for (const [from, to] of Object.entries(mapping)) {
    const publicId = from.trim()
    const upstreamId = asString(to)
    if (!publicId || !upstreamId) continue
    out[publicId] = upstreamId
  }
  return out
}

function rowFromMetadata(
  id: string,
  metadata: UpstreamModelMetadata | undefined,
  upstreamId?: string
): AccountModelCapabilityRow {
  const hasMetadata = Boolean(
    metadata &&
      (Boolean(metadata.credit_multiplier) ||
        (metadata.pricing_labels?.length ?? 0) > 0 ||
        metadata.reasoning !== undefined ||
        (metadata.supported_reasoning_levels?.length ?? 0) > 0 ||
        (metadata.input_modalities?.length ?? 0) > 0 ||
        (metadata.output_modalities?.length ?? 0) > 0 ||
        (metadata.service_kinds?.length ?? 0) > 0 ||
        metadata.supported_endpoints !== undefined ||
        (metadata.context_window ?? 0) > 0 ||
        (metadata.max_context_window ?? 0) > 0 ||
        (metadata.max_input_tokens ?? 0) > 0 ||
        (metadata.max_output_tokens ?? 0) > 0 ||
        Boolean(metadata.display_name) ||
        Boolean(metadata.description))
  )
  return {
    id,
    displayName: metadata?.display_name,
    description: asString(metadata?.description),
    upstreamId: upstreamId && upstreamId !== id ? upstreamId : undefined,
    creditMultiplier: formatCreditMultiplier(metadata?.credit_multiplier),
    pricingLabels: metadata?.pricing_labels ?? [],
    reasoning: metadata?.reasoning,
    defaultReasoningLevel: metadata?.default_reasoning_level,
    reasoningLevels: metadata?.supported_reasoning_levels ?? [],
    inputModalities: metadata?.input_modalities ?? [],
    outputModalities: metadata?.output_modalities ?? [],
    serviceKinds: metadata?.service_kinds?.length ? metadata.service_kinds : ['unknown'],
    declaredEndpoints: metadata?.declared_endpoints,
    supportedEndpoints: metadata?.supported_endpoints,
    classificationSource: metadata?.classification_source,
    integrationStatus: metadata?.supported_endpoints === undefined
      ? 'unverified'
      : metadata.supported_endpoints.length > 0 ? 'integrated' : 'discovered_only',
    contextWindow: metadata?.context_window,
    maxContextWindow: metadata?.max_context_window,
    maxInputTokens: metadata?.max_input_tokens,
    maxOutputTokens: metadata?.max_output_tokens,
    hasMetadata,
  }
}

function formatCreditMultiplier(value?: string): string | undefined {
  if (!value) return undefined
  const match = value.match(/^([~～≈]?)\s*x?\s*(\d+(?:\.\d+)?)\s*x?(?:\s+credits?)?$/i)
  return match ? `${match[1] ? '≈' : ''}${match[2]}x` : value
}

function lookupMetadata(
  models: Record<string, UpstreamModelMetadata> | undefined,
  ...ids: Array<string | undefined>
): UpstreamModelMetadata | undefined {
  if (!models) return undefined
  for (const id of ids) {
    if (!id) continue
    if (models[id]) return models[id]
  }
  return undefined
}

/** Build a stable, sorted model+capability list from account credentials/extra. */
export function buildAccountModelCapabilityRows(account: {
  credentials?: Record<string, unknown> | null
  extra?: Record<string, unknown> | null
}): AccountModelCapabilityRow[] {
  const mapping = parseModelMapping(account.credentials)
  const snapshot = parseUpstreamModelMetadataSnapshot(account.extra)
  const models = snapshot?.models
  const catalog = snapshot?.catalog_model_ids === undefined ? undefined : new Set(snapshot.catalog_model_ids)
  const rows = new Map<string, AccountModelCapabilityRow>()

  for (const [publicId, upstreamId] of Object.entries(mapping)) {
    if (catalog && !catalog.has(upstreamId)) continue
    rows.set(
      publicId,
      rowFromMetadata(publicId, lookupMetadata(models, upstreamId, publicId), upstreamId)
    )
  }

  if (models) {
    for (const [modelId, metadata] of Object.entries(models)) {
      if (catalog && !catalog.has(modelId)) continue
      if (rows.has(modelId)) continue
      const alreadyCovered = [...rows.values()].some((row) => row.upstreamId === modelId)
      if (alreadyCovered) continue
      rows.set(modelId, rowFromMetadata(modelId, metadata))
    }
  }

  for (const modelId of catalog ?? []) {
    if (rows.has(modelId) || [...rows.values()].some(row => row.upstreamId === modelId)) continue
    rows.set(modelId, rowFromMetadata(modelId, models?.[modelId]))
  }

  return [...rows.values()].sort((a, b) => a.id.localeCompare(b.id))
}

/** Use the server's derived native capabilities and admission status in account details too. */
export function buildAccountModelServiceCapabilityRows(
  credentials: Record<string, unknown> | undefined,
  services: ModelServiceRow[]
): AccountModelCapabilityRow[] {
  const models = Object.fromEntries(services.filter(row => row.model_id).map(row => [row.model_id, {
    ...row.metadata,
    service_kinds: row.service_kinds ?? [],
    input_modalities: row.input_modalities ?? [],
    output_modalities: row.output_modalities ?? [],
    declared_endpoints: row.declared_endpoints ?? undefined,
    supported_endpoints: row.supported_endpoints ?? undefined,
    classification_source: row.classification_source,
  }]))
  const states = new Map(services.map(row => [row.model_id, row]))
  return buildAccountModelCapabilityRows({
    credentials,
    extra: { upstream_model_metadata: { models, catalog_model_ids: Object.keys(models) } }
  }).map(row => {
    const state = states.get(row.upstreamId || row.id)
    return { ...row, integrationStatus: state?.integration_status ?? row.integrationStatus, blockingReason: state?.blocking_reason }
  })
}
