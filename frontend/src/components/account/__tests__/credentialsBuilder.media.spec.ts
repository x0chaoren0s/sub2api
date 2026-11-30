import { describe, expect, it } from 'vitest'
import * as builder from '../credentialsBuilder'

describe('media provider credentials', () => {
  it('parses only an official Cloudflare Workers AI account URL', () => {
    const id = 'a'.repeat(32)
    expect(builder.cloudflareAccountID(`https://api.cloudflare.com/client/v4/accounts/${id}/ai/`)).toBe(id)
    expect(builder.cloudflareAccountID(`https://example.com/client/v4/accounts/${id}/ai`)).toBe('')
    expect(builder.cloudflareAccountID(`https://api.cloudflare.com/client/v4/accounts/${id}/ai?token=x`)).toBe('')
  })

  it('validates account IDs and tokens without mutating invalid credentials', () => {
    const credentials = { api_key: 'ordinary-key' }
    expect(builder.applyMediaProviderCredentials(credentials, {
      provider: 'cloudflare', accountID: 'invalid', apiKey: 'token'
    })).toBe('cloudflareAccountIDInvalid')
    expect(credentials).toEqual({ api_key: 'ordinary-key' })
    expect(builder.applyMediaProviderCredentials(credentials, {
      provider: 'cloudflare', accountID: 'a'.repeat(32), apiKey: '', hasExistingApiKey: true
    })).toBe('cloudflareTokenRequired')
    expect(builder.applyMediaProviderCredentials(credentials, {
      provider: 'cloudflare', accountID: 'a'.repeat(32), apiKey: 'bad\n token'
    })).toBe('cloudflareTokenInvalid')
  })

  it('does not reuse a token across providers, while preserving unknown providers', () => {
    expect(builder.applyMediaProviderCredentials({}, {
      provider: '', originalProvider: 'cloudflare', apiKey: '', hasExistingApiKey: true
    })).toBe('apiKeyRequired')
    const credentials = { media_provider: 'future', custom: true }
    expect(builder.applyMediaProviderCredentials(credentials, {
      provider: 'future', originalProvider: 'future', apiKey: ''
    })).toBeNull()
    expect(credentials).toEqual({ media_provider: 'future', custom: true })
  })

  it.each(['edge-tts', 'google-tts'])('omits credentials for %s and retains unrelated settings', (provider) => {
    const credentials = { api_key: 'old', base_url: 'https://old.example', model_mapping: { voice: 'upstream' } }
    expect(builder.applyMediaProviderCredentials(credentials, { provider, apiKey: '' })).toBeNull()
    expect(credentials).toEqual({ media_provider: provider, model_mapping: { voice: 'upstream' } })
  })
})
