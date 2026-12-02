package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type countedServiceSnapshot struct{ calls *int }

func (s countedServiceSnapshot) MarshalJSON() ([]byte, error) {
	*s.calls++
	return []byte(`{"catalog_model_ids":["en"],"models":{"en":{"id":"en","service_kinds":["tts"],"supported_endpoints":["/v1/audio/speech"]}}}`), nil
}

func TestModelServiceRowsDecodeSnapshotOncePerAccount(t *testing.T) {
	calls := 0
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Extra: map[string]any{UpstreamModelMetadataExtraKey: countedServiceSnapshot{calls: &calls}}}
	rows := AccountModelServiceRows(account)
	require.Len(t, rows, 1)
	require.Equal(t, "integrated", rows[0].IntegrationStatus)
	require.Equal(t, 1, calls, "large voice catalogs must not be decoded again for each admission check")
	_, preserved := account.Extra[UpstreamModelMetadataExtraKey].(countedServiceSnapshot)
	require.True(t, preserved, "listing must not modify the account's stored snapshot")
}

func TestUpstreamCatalogRetainsSpecializedServiceMetadata(t *testing.T) {
	_, metadata, err := extractUpstreamModelCatalog([]byte(`{"data":[
		{"id":"vendor/embed:free","input_modalities":["text","image"],"output_modalities":["embeddings"],
		 "service_kinds":["embeddings"],"declared_endpoints":["/v1/embeddings"],
		 "supported_endpoints":["/v1/embeddings"],"classification_source":"upstream"},
		{"id":"vendor/voice:free","output_modalities":["speech"],"supported_endpoints":[]}
	]}`), false)
	require.NoError(t, err)
	body, err := json.Marshal(metadata)
	require.NoError(t, err)
	var decoded map[string]map[string]any
	require.NoError(t, json.Unmarshal(body, &decoded))
	require.Equal(t, []any{"embeddings"}, decoded["vendor/embed:free"]["output_modalities"])
	require.Equal(t, []any{"embeddings"}, decoded["vendor/embed:free"]["service_kinds"])
	require.Equal(t, []any{"/v1/embeddings"}, decoded["vendor/embed:free"]["supported_endpoints"])
	require.Equal(t, []any{}, decoded["vendor/voice:free"]["supported_endpoints"])
}

func TestAuthoritativeEmptyCatalogNeverAllowsArbitraryModels(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Extra: map[string]any{UpstreamModelMetadataExtraKey: map[string]any{
			"catalog_model_ids": []any{}, "models": map[string]any{},
		}}}
	require.False(t, account.IsModelSupported("arbitrary-paid-model"))
}

func TestSyncCatalogPersistsEmbeddingMetadataWithoutChatCompleteness(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{{
		StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(`{"data":[
			{"id":"vendor/embed:free","input_modalities":["text"],"output_modalities":["embeddings"],"supported_endpoints":["/v1/embeddings"]}
		]}`)),
	}, {
		StatusCode: http.StatusBadGateway,
		Body:       io.NopCloser(strings.NewReader(`registry unavailable`)),
	}}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
	account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "key", "base_url": "https://provider.example/v1"}}
	_, err := svc.SyncUpstreamModelCatalogForScheduling(context.Background(), account)
	require.NoError(t, err)
	snapshot := account.GetUpstreamModelMetadataSnapshot()
	require.NotNil(t, snapshot)
	require.Contains(t, snapshot.Models, "vendor/embed:free")
	body, err := json.Marshal(snapshot.Models["vendor/embed:free"])
	require.NoError(t, err)
	require.Contains(t, string(body), `"output_modalities":["embeddings"]`)
}

func TestModelServiceClassificationAndEndpointIsolation(t *testing.T) {
	for _, tt := range []struct {
		name             string
		body             string
		kinds            []string
		chat, embeddings bool
	}{
		{"vision chat", `{"id":"m","input_modalities":["text","image"],"output_modalities":["text"],"supported_endpoints":["/v1/chat/completions"]}`, []string{"chat"}, true, false},
		{"embedding", `{"id":"m","output_modalities":["embeddings"],"supported_endpoints":["/v1/embeddings"]}`, []string{"embeddings"}, false, true},
		{"discovered voice", `{"id":"m","output_modalities":["speech"],"declared_endpoints":["/api/v1/audio/speech"],"supported_endpoints":[]}`, []string{"tts"}, false, false},
		{"legacy unknown", `{"id":"m"}`, nil, true, true},
		{"music is not chat", `{"id":"m","output_modalities":["text","audio"],"declared_endpoints":["/api/v1/chat/completions"],"supported_endpoints":[]}`, []string{"audio"}, false, false},
		{"multi purpose", `{"id":"m","service_kinds":["decisions","extractions"],"supported_endpoints":[]}`, []string{"decisions", "extractions"}, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, entries, err := extractUpstreamModelCatalog([]byte(`{"data":[`+tt.body+`]}`), false)
			require.NoError(t, err)
			meta := entries["m"]
			require.Equal(t, tt.kinds, ModelServiceKinds(meta))
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{"m": meta}})
			require.Equal(t, tt.chat, ModelSupportsEndpoint(account, "m", "/v1/messages"))
			require.Equal(t, tt.embeddings, ModelSupportsEndpoint(account, "m", "/v1/embeddings"))
		})
	}
}

func TestSyncAuthoritativeEmptyCatalogAndRefreshFailure(t *testing.T) {
	for _, payload := range []string{`{"data":[]}`, `[]`} {
		t.Run(payload, func(t *testing.T) {
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))},
				{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"error":{"code":503,"message":"unavailable"}}`))},
			}}
			repo := &upstreamModelMetadataRepoStub{}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
			account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
				"api_key": "key", "base_url": "https://provider.example/v1", "model_mapping": map[string]any{"old": "old"},
			}}
			result, err := svc.SyncUpstreamModelCatalogForScheduling(context.Background(), account)
			require.NoError(t, err)
			require.Empty(t, result.Models)
			require.NotNil(t, account.GetUpstreamModelMetadataSnapshot().CatalogModelIDs)
			require.False(t, account.IsModelSupported("old"))
			require.False(t, account.IsModelSupported("arbitrary"))
			before, _ := json.Marshal(account.Extra)
			_, err = svc.SyncUpstreamModelCatalogForScheduling(context.Background(), account)
			require.Error(t, err)
			after, _ := json.Marshal(account.Extra)
			require.Equal(t, string(before), string(after))
		})
	}
}

func TestFreshEndpointRevocationDoesNotResurrectPreviousSupport(t *testing.T) {
	primary := UpstreamModelMetadata{ID: "m", SupportedEndpoints: []string{}}
	old := UpstreamModelMetadata{ID: "m", SupportedEndpoints: []string{"/v1/chat/completions"}}
	merged, _ := mergeUpstreamModelMetadata(primary, old)
	require.NotNil(t, merged.SupportedEndpoints)
	require.Empty(t, merged.SupportedEndpoints)
	encoded, err := json.Marshal(merged)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"supported_endpoints":[]`)
}

func TestModelServiceRowsReportPerPurposeIntegrationAndUnknowns(t *testing.T) {
	account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"openai_capabilities": []any{"chat_completions", "embeddings"}}}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{
			"multi": {ID: "multi", ServiceKinds: []string{"embeddings", "tts"},
				DeclaredEndpoints: []string{"/v1/embeddings", "/v1/audio/speech"}, SupportedEndpoints: []string{"/v1/embeddings"}},
			"id-only": {ID: "id-only"},
		},
	})
	rows := AccountModelServiceRows(account)
	require.Len(t, rows, 2)
	require.Equal(t, "id-only", rows[0].ModelID)
	require.Equal(t, []string{"unknown"}, rows[0].ServiceKinds, "missing information must remain undeclared")
	data, err := json.Marshal(rows[1])
	require.NoError(t, err)
	var row map[string]any
	require.NoError(t, json.Unmarshal(data, &row))
	statuses, ok := row["service_statuses"].(map[string]any)
	require.True(t, ok, "each purpose must carry its own integration state")
	embeddings, ok := statuses["embeddings"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "integrated", embeddings["integration_status"])
	tts, ok := statuses["tts"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "discovered_only", tts["integration_status"])
}

func TestNativeModelServiceRowsRespectAccountDisabledState(t *testing.T) {
	rows := AccountModelServiceRows(&Account{ID: 8, Platform: PlatformGrok, Type: AccountTypeAPIKey, Status: StatusDisabled})
	require.NotEmpty(t, rows)
	nativeCount := 0
	for _, row := range rows {
		if row.ModelID != "" {
			continue
		}
		nativeCount++
		require.Equal(t, "account_disabled", row.BlockingReason)
	}
	require.Equal(t, 3, nativeCount)
}

func TestUpstreamCatalogOAuthRequestUsesCapturedCredentialIdentity(t *testing.T) {
	parentID := int64(11)
	shadow := &Account{ID: 12, ParentAccountID: &parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	parent := &Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "synthetic-captured-token"}}
	ctx := WithUpstreamModelCatalogCredentialAccount(context.Background(), parent)
	svc := &AccountTestService{}
	req, err := svc.buildOpenAIOAuthUpstreamModelsRequest(ctx, shadow)
	require.NoError(t, err, "request and transaction must use the same captured parent identity")
	require.Equal(t, "Bearer synthetic-captured-token", req.Header.Get("Authorization"))
	require.Nil(t, shadow.Credentials, "captured parent credentials must never be copied into the shadow")
}

func (r *upstreamModelMetadataRepoStub) PersistUpstreamModelCatalog(ctx context.Context, expected *Account, snapshot UpstreamModelMetadataSnapshot, models []string, scheduling bool) (*Account, error) {
	if r.err != nil {
		return nil, r.err
	}
	if scheduling && r.credentialsErr != nil {
		return nil, r.credentialsErr
	}
	current := expected
	if r.account != nil {
		current = r.account
	}
	merged, mapping := MergeUpstreamModelCatalogSnapshot(current, snapshot, models, scheduling)
	updated := *current
	updated.Extra = shallowCopyMap(current.Extra)
	updated.Credentials = shallowCopyMap(current.Credentials)
	updated.SetUpstreamModelMetadataSnapshot(merged)
	observation, err := MergeUpstreamModelCatalogGrokObservation(ctx, current)
	if err != nil {
		return nil, err
	}
	for key, value := range observation {
		updated.Extra[key] = value
	}
	if scheduling {
		raw := make(map[string]any, len(mapping))
		for key, value := range mapping {
			raw[key] = value
		}
		updated.Credentials["model_mapping"] = raw
		r.credentialsUpdates = updated.Credentials
	}
	r.accountID = expected.ID
	r.updates = map[string]any{UpstreamModelMetadataExtraKey: merged}
	return &updated, nil
}
