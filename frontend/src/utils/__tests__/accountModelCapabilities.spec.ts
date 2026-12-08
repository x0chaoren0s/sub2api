import { describe, expect, it } from 'vitest'
import {
  buildAccountModelCapabilityRows,
  buildAccountModelServiceCapabilityRows,
  parseUpstreamModelMetadataSnapshot
} from '../accountModelCapabilities'

describe('accountModelCapabilities', () => {
  it('keeps server-derived native image capabilities and account restrictions in account details', () => {
    const rows = buildAccountModelServiceCapabilityRows({ model_mapping: { image: 'native-image' } }, [{
      account_id: 1, account_name: 'Codex', platform: 'openai', model_id: 'native-image',
      service_kinds: ['images'], input_modalities: ['text', 'image'], output_modalities: ['image'],
      declared_endpoints: ['/v1/images/generations'], supported_endpoints: ['/v1/images/generations'],
      classification_source: 'native_adapter', integration_status: 'discovered_only',
      blocking_reason: 'model_not_allowed', metadata: { id: 'native-image', description: '原生生图模型说明' }
    }])
    expect(rows).toHaveLength(1)
    expect(rows[0]).toMatchObject({
      id: 'image', upstreamId: 'native-image', description: '原生生图模型说明', serviceKinds: ['images'],
      integrationStatus: 'discovered_only', blockingReason: 'model_not_allowed'
    })
  })
  it('preserves omitted versus empty endpoints and authoritative empty catalogs', () => {
    const snapshot = parseUpstreamModelMetadataSnapshot({
      upstream_model_metadata: {
        catalog_model_ids: [],
        models: {
          declared: {
            id: 'declared', service_kinds: ['images'], output_modalities: ['image'],
            declared_endpoints: ['/v1/images/generations'], supported_endpoints: [],
            classification_source: 'upstream'
          },
          unknown: { id: 'unknown' }
        }
      }
    })
    expect(snapshot?.catalog_model_ids).toEqual([])
    expect(snapshot?.models?.declared).toMatchObject({
      service_kinds: ['images'], output_modalities: ['image'],
      supported_endpoints: [], classification_source: 'upstream'
    })
    expect(snapshot?.models?.unknown.supported_endpoints).toBeUndefined()
    expect(buildAccountModelCapabilityRows({
      credentials: { model_mapping: { retired: 'retired' } },
      extra: { upstream_model_metadata: { catalog_model_ids: [], models: {} } }
    })).toEqual([])
  })

  it('shows dedicated service metadata and ID-only catalog rows without assuming chat', () => {
    const rows = buildAccountModelCapabilityRows({
      extra: { upstream_model_metadata: {
        catalog_model_ids: ['vector', 'id-only'],
        models: {
          vector: {
            id: 'vector', service_kinds: ['embeddings'], input_modalities: ['text'],
            output_modalities: ['embeddings'], declared_endpoints: ['/v1/embeddings'],
            supported_endpoints: [], classification_source: 'upstream'
          }
        }
      } }
    })
    expect(rows.map(row => row.id)).toEqual(['id-only', 'vector'])
    expect(rows[1]).toMatchObject({
      serviceKinds: ['embeddings'], outputModalities: ['embeddings'],
      supportedEndpoints: [], integrationStatus: 'discovered_only', hasMetadata: true
    })
    expect(rows[0]).toMatchObject({
      serviceKinds: ['unknown'], integrationStatus: 'unverified'
    })
  })

  it('keeps declared multipliers, free tiers and badges through model aliases', () => {
    const rows = buildAccountModelCapabilityRows({
      credentials: { model_mapping: { 'free-alias': 'free' } },
      extra: { upstream_model_metadata: { models: {
        free: { id: 'free', credit_multiplier: 'x0.00', pricing_labels: ['限时免费'] },
        glm: { id: 'glm', credit_multiplier: '～0.75x' },
        paid: { id: 'paid', credit_multiplier: 'x0.29 credits' },
        unknown: { id: 'unknown' },
      } } },
    })
    expect(rows.find(row => row.id === 'free-alias')).toMatchObject({
      creditMultiplier: '0.00x', pricingLabels: ['限时免费'], hasMetadata: true,
    })
    expect(rows.find(row => row.id === 'glm')?.creditMultiplier).toBe('≈0.75x')
    expect(rows.find(row => row.id === 'paid')?.creditMultiplier).toBe('0.29x')
    expect(rows.find(row => row.id === 'unknown')?.creditMultiplier).toBeUndefined()
  })

  it('parses upstream metadata snapshot from account.extra', () => {
    const snapshot = parseUpstreamModelMetadataSnapshot({
      upstream_model_metadata: {
        source: 'upstream',
        synced_at: '2026-11-23T00:00:00Z',
        models: {
          'gpt-5.4': {
            id: 'gpt-5.4',
            reasoning: true,
            supported_reasoning_levels: ['low', 'high'],
            input_modalities: ['text', 'image'],
            context_window: 1_000_000,
            max_input_tokens: 900_000,
            max_output_tokens: 64_000
          }
        }
      }
    })
    expect(snapshot?.source).toBe('upstream')
    expect(snapshot?.models?.['gpt-5.4']?.max_input_tokens).toBe(900_000)
  })

  it('prefers public mapping aliases and resolves metadata via upstream target', () => {
    const rows = buildAccountModelCapabilityRows({
      credentials: {
        model_mapping: {
          'public-alias': 'upstream-model',
          'same-id': 'same-id'
        }
      },
      extra: {
        upstream_model_metadata: {
          models: {
            'upstream-model': {
              id: 'upstream-model',
              display_name: 'Upstream',
              reasoning: true,
              input_modalities: ['text'],
              context_window: 200_000,
              max_output_tokens: 16_000
            },
            'orphan-model': {
              id: 'orphan-model',
              input_modalities: ['text', 'image'],
              context_window: 128_000
            }
          }
        }
      }
    })

    expect(rows.map((row) => row.id)).toEqual(['orphan-model', 'public-alias', 'same-id'])
    expect(rows[1]).toMatchObject({
      id: 'public-alias',
      upstreamId: 'upstream-model',
      reasoning: true,
      contextWindow: 200_000,
      hasMetadata: true
    })
    expect(rows[2].upstreamId).toBeUndefined()
    expect(rows[0].inputModalities).toEqual(['text', 'image'])
  })

  it('marks models without capability fields as incomplete', () => {
    const rows = buildAccountModelCapabilityRows({
      credentials: { model_mapping: { bare: 'bare' } },
      extra: { upstream_model_metadata: { models: {} } }
    })
    expect(rows).toEqual([
      expect.objectContaining({ id: 'bare', hasMetadata: false, reasoningLevels: [], inputModalities: [] })
    ])
  })
})
