export const MODEL_SERVICE_KINDS = [
  'chat', 'embeddings', 'rerank', 'images', 'videos', 'tts', 'stt', 'audio',
  'decisions', 'extractions', 'search', 'fetch', 'systemone', 'unknown'
] as const

export type ModelServiceKind = typeof MODEL_SERVICE_KINDS[number]
