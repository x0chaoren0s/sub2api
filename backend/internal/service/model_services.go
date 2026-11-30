package service

import (
	"encoding/json"
	"slices"
	"strings"
)

var modelServiceKindOrder = []string{"chat", "embeddings", "rerank", "images", "videos", "tts", "stt", "audio", "decisions", "extractions", "search", "fetch", "systemone", "unknown"}

// nil is unknown; [] explicitly declares no supported endpoints.
func (m UpstreamModelMetadata) MarshalJSON() ([]byte, error) {
	type plain UpstreamModelMetadata
	var endpoints *[]string
	if m.SupportedEndpoints != nil {
		endpoints = &m.SupportedEndpoints
	}
	return json.Marshal(struct {
		plain
		SupportedEndpoints *[]string `json:"supported_endpoints,omitempty"`
	}{plain(m), endpoints})
}

func (s UpstreamModelMetadataSnapshot) MarshalJSON() ([]byte, error) {
	type plain UpstreamModelMetadataSnapshot
	var ids *[]string
	if s.CatalogModelIDs != nil {
		ids = &s.CatalogModelIDs
	}
	return json.Marshal(struct {
		plain
		CatalogModelIDs *[]string `json:"catalog_model_ids,omitempty"`
	}{plain(s), ids})
}

func normalizeModelServiceStrings(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" && !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	return out
}

func normalizeModelServiceKinds(kinds []string) []string {
	out := make([]string, 0, len(kinds))
	for _, kind := range normalizeModelServiceStrings(kinds) {
		if slices.Contains(modelServiceKindOrder, kind) {
			out = append(out, kind)
		}
	}
	return out
}

func normalizeModelServiceEndpoint(endpoint string) string {
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if strings.HasPrefix(endpoint, "/api/") {
		endpoint = strings.TrimPrefix(endpoint, "/api")
	}
	if strings.HasPrefix(endpoint, "/v1/") || strings.HasPrefix(endpoint, "/alpha/") {
		return endpoint
	}
	if strings.HasPrefix(endpoint, "/") {
		return "/v1" + endpoint
	}
	return ""
}

func endpointModelServiceKind(endpoint string) string {
	switch normalizeModelServiceEndpoint(endpoint) {
	case "/v1/messages", "/v1/chat/completions", "/v1/completions", "/v1/responses":
		return "chat"
	case "/v1/embeddings":
		return "embeddings"
	case "/v1/rerank":
		return "rerank"
	case "/v1/images", "/v1/images/generations", "/v1/images/edits":
		return "images"
	case "/v1/videos":
		return "videos"
	case "/v1/tts", "/v1/audio/speech":
		return "tts"
	case "/v1/stt", "/v1/audio/transcriptions":
		return "stt"
	case "/alpha/decisions":
		return "decisions"
	case "/alpha/extractions":
		return "extractions"
	case "/v1/alpha/search", "/v1/web_search", "/v1/x_search":
		return "search"
	case "/v1/web_fetch":
		return "fetch"
	case "/v1/systemone":
		return "systemone"
	default:
		return ""
	}
}

func ModelServiceKinds(metadata UpstreamModelMetadata) []string {
	kinds := normalizeModelServiceKinds(metadata.ServiceKinds)
	outputs := normalizeModelServiceStrings(metadata.OutputModalities)
	for _, output := range outputs {
		kind := map[string]string{"embeddings": "embeddings", "embedding": "embeddings", "image": "images", "video": "videos", "speech": "tts", "transcription": "stt", "audio": "audio", "rerank": "rerank", "decisions": "decisions", "extractions": "extractions"}[output]
		if kind != "" && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	endpoints := metadata.DeclaredEndpoints
	if endpoints == nil {
		endpoints = metadata.SupportedEndpoints
	}
	for _, endpoint := range endpoints {
		kind := endpointModelServiceKind(endpoint)
		if kind == "chat" && len(outputs) > 0 && (len(outputs) != 1 || outputs[0] != "text") {
			continue
		}
		if kind != "" && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) == 0 && len(outputs) == 1 && outputs[0] == "text" {
		kinds = append(kinds, "chat")
	}
	if len(kinds) > 1 {
		kinds = slices.DeleteFunc(kinds, func(k string) bool { return k == "unknown" })
	}
	if len(kinds) == 0 {
		return nil
	}
	return kinds
}

func accountCatalogAllowsModel(account *Account, model string) bool {
	if account == nil {
		return false
	}
	snapshot := account.GetUpstreamModelMetadataSnapshot()
	if snapshot == nil || snapshot.CatalogModelIDs == nil || strings.TrimSpace(model) == "" {
		return true
	}
	target := accountModelServiceTarget(account, model)
	return slices.Contains(snapshot.CatalogModelIDs, target) ||
		slices.Contains(snapshot.CatalogModelIDs, normalizeRequestedModelForLookup(account.Platform, target))
}

// Chat protocols can be bridged; specialized purposes cannot.
func ModelSupportsEndpoint(account *Account, model, endpoint string) bool {
	if !accountCatalogAllowsModel(account, model) {
		return false
	}
	metadata := accountModelServiceMetadata(account, model)
	kind := endpointModelServiceKind(endpoint)
	if metadata.SupportedEndpoints != nil {
		for _, supported := range metadata.SupportedEndpoints {
			if normalizeModelServiceEndpoint(supported) == normalizeModelServiceEndpoint(endpoint) || (kind == "chat" && endpointModelServiceKind(supported) == "chat") {
				return true
			}
		}
		return false
	}
	kinds := ModelServiceKinds(metadata)
	return len(kinds) == 0 || (kind != "" && slices.Contains(kinds, kind))
}

func modelServiceEndpointIntegrated(account *Account, kind, endpoint string) bool {
	switch kind {
	case "chat":
		return !account.IsTypeSafe() && (!account.IsOpenAICompatible() || account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	case "embeddings":
		return account.IsOpenAI() && account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings)
	case "images":
		return (account.IsOpenAI() || account.IsGrok()) && (account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative) || account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityBasic))
	case "videos":
		return account.IsGrok()
	case "tts":
		return account.IsGrok() && endpoint == "/v1/tts"
	case "stt":
		return account.IsGrok() && (endpoint == "/v1/tts" || endpoint == "/v1/stt")
	case "search":
		return (account.IsGrok() && (endpoint == "/v1/web_search" || endpoint == "/v1/x_search")) || (account.IsOpenAI() && endpoint == "/v1/alpha/search" && account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityAlphaSearch))
	case "systemone":
		return account.IsTypeSafe()
	default:
		return false
	}
}
