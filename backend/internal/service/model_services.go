package service

import (
	"encoding/json"
	"slices"
	"sort"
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
	if IsModelServiceModelHidden(account, model) {
		return false
	}
	snapshot := account.GetUpstreamModelMetadataSnapshot()
	if snapshot == nil || snapshot.CatalogModelIDs == nil || strings.TrimSpace(model) == "" {
		return true
	}
	target := accountModelServiceTarget(account, model)
	return slices.Contains(snapshot.CatalogModelIDs, target) ||
		slices.Contains(snapshot.CatalogModelIDs, normalizeRequestedModelForLookup(account.Platform, target)) ||
		codexCatalogAllowsNativeImage(account, target, snapshot.CatalogModelIDs)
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

type ModelServiceRow struct {
	AccountID            int64                              `json:"account_id"`
	AccountName          string                             `json:"account_name"`
	Platform             string                             `json:"platform"`
	ModelID              string                             `json:"model_id"`
	Hidden               bool                               `json:"hidden"`
	Enabled              bool                               `json:"enabled"`
	ServiceKinds         []string                           `json:"service_kinds"`
	InputModalities      []string                           `json:"input_modalities"`
	OutputModalities     []string                           `json:"output_modalities"`
	DeclaredEndpoints    []string                           `json:"declared_endpoints,omitempty"`
	SupportedEndpoints   []string                           `json:"supported_endpoints"`
	ClassificationSource string                             `json:"classification_source"`
	IntegrationStatus    string                             `json:"integration_status"`
	BlockingReason       string                             `json:"blocking_reason,omitempty"`
	ServiceStatuses      map[string]ModelServiceIntegration `json:"service_statuses"`
	SyncedAt             string                             `json:"synced_at,omitempty"`
	Metadata             UpstreamModelMetadata              `json:"metadata"`
	LastCall             *ModelServiceCallObservation       `json:"last_call,omitempty"`
}

type ModelServiceIntegration struct {
	IntegrationStatus string `json:"integration_status"`
	BlockingReason    string `json:"blocking_reason,omitempty"`
}

func modelServiceIntegration(account *Account, kind string, endpoints []string, model string, native bool) ModelServiceIntegration {
	state := ModelServiceIntegration{IntegrationStatus: "discovered_only", BlockingReason: "endpoint_not_integrated"}
	if IsModelServiceModelHidden(account, model) {
		state.BlockingReason = "model_disabled"
		return state
	}
	if model != "" && !account.IsModelSupported(model) {
		state.BlockingReason = "model_not_allowed"
		return state
	}
	for _, endpoint := range endpoints {
		if endpointModelServiceKind(endpoint) != kind {
			continue
		}
		if modelServiceEndpointIntegrated(account, kind, normalizeModelServiceEndpoint(endpoint)) &&
			(native || ModelSupportsEndpoint(account, model, endpoint)) {
			state.IntegrationStatus, state.BlockingReason = "integrated", ""
			break
		}
	}
	if state.IntegrationStatus == "integrated" && (account.Status != StatusActive || !account.Schedulable) {
		state.BlockingReason = "account_disabled"
	}
	if state.IntegrationStatus == "integrated" && isCloudflareWorkersAIAccount(account) {
		if _, err := cloudflareWorkersAIBaseURL(account); err != nil {
			state.BlockingReason = "provider_config_invalid"
		} else if strings.TrimSpace(account.GetCredential("api_key")) == "" {
			state.BlockingReason = "credentials_missing"
		}
	}
	return state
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
		return account.IsOpenAI() && endpoint == "/v1/audio/speech" && account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySpeech) ||
			account.IsGrok() && endpoint == "/v1/tts"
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

func AccountModelServiceRows(account *Account) []ModelServiceRow {
	if account == nil {
		return nil
	}
	snapshot := account.GetUpstreamModelMetadataSnapshot()
	local := *account
	local.modelServiceSnapshot = snapshot
	account = &local
	ids := make(map[string]bool)
	if snapshot != nil {
		for id := range snapshot.Models {
			ids[id] = true
		}
		if snapshot.CatalogModelIDs != nil {
			ids = make(map[string]bool)
			for _, id := range snapshot.CatalogModelIDs {
				ids[id] = true
			}
		}
	}
	if snapshot == nil || snapshot.CatalogModelIDs == nil {
		for _, target := range account.GetModelMapping() {
			if target != "" && !strings.Contains(target, "*") {
				ids[target] = true
			}
		}
	}
	for _, id := range codexNativeImageModelIDs(account) {
		ids[id] = true
	}
	rows := make([]ModelServiceRow, 0, len(ids)+4)
	for id := range ids {
		metadata := accountModelServiceMetadata(account, id)
		kinds, source := ModelServiceKinds(metadata), metadata.ClassificationSource
		if len(kinds) == 0 {
			kinds = []string{"unknown"}
		}
		row := ModelServiceRow{AccountID: account.ID, AccountName: account.Name, Platform: account.Platform, ModelID: id, ServiceKinds: kinds, InputModalities: metadata.InputModalities, OutputModalities: metadata.OutputModalities, DeclaredEndpoints: metadata.DeclaredEndpoints, SupportedEndpoints: metadata.SupportedEndpoints, ClassificationSource: source, IntegrationStatus: "discovered_only", BlockingReason: "endpoint_not_integrated", Metadata: metadata}
		row.Hidden = IsModelServiceModelHidden(account, id)
		row.Enabled = account.IsModelSupported(id)
		if snapshot != nil {
			row.SyncedAt = snapshot.SyncedAt
			if source == "provider_adapter" {
				if _, discovered := snapshot.Models[id]; !discovered && !slices.Contains(snapshot.CatalogModelIDs, id) {
					row.SyncedAt = ""
				}
			}
		}
		endpoints := metadata.SupportedEndpoints
		if endpoints == nil {
			endpoints = metadata.DeclaredEndpoints
		}
		if endpoints == nil && slices.Contains(kinds, "chat") {
			endpoints = []string{"/v1/chat/completions"}
		}
		row.ServiceStatuses = make(map[string]ModelServiceIntegration, len(kinds))
		for _, kind := range kinds {
			state := modelServiceIntegration(account, kind, endpoints, id, false)
			row.ServiceStatuses[kind] = state
			if state.IntegrationStatus == "integrated" || row.BlockingReason == "endpoint_not_integrated" {
				row.IntegrationStatus, row.BlockingReason = state.IntegrationStatus, state.BlockingReason
			}
		}
		rows = append(rows, row)
	}
	native := map[string][]string{}
	if account.IsGrok() {
		native = map[string][]string{"tts": {"/v1/tts"}, "stt": {"/v1/stt"}, "search": {"/v1/web_search", "/v1/x_search"}}
	} else if account.IsTypeSafe() {
		native = map[string][]string{"systemone": {"/v1/systemone"}}
	}
	for kind, endpoints := range native {
		state := modelServiceIntegration(account, kind, endpoints, "", true)
		rows = append(rows, ModelServiceRow{AccountID: account.ID, AccountName: account.Name, Platform: account.Platform, ServiceKinds: []string{kind}, SupportedEndpoints: endpoints, ClassificationSource: "provider", IntegrationStatus: state.IntegrationStatus, BlockingReason: state.BlockingReason, ServiceStatuses: map[string]ModelServiceIntegration{kind: state}})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ModelID == rows[j].ModelID {
			return strings.Join(rows[i].ServiceKinds, ",") < strings.Join(rows[j].ServiceKinds, ",")
		}
		return rows[i].ModelID < rows[j].ModelID
	})
	return rows
}
