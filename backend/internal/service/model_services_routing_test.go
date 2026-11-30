//go:build unit

package service

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const modelServicesMixedCatalog = `{"data":[
	{"id":"legacy"},
	{"id":"chat","service_kinds":["chat"],"supported_endpoints":["/v1/messages"]},
	{"id":"embedding","service_kinds":["embeddings"],"supported_endpoints":["/v1/embeddings"]},
	{"id":"image","service_kinds":["images"],"supported_endpoints":["/v1/images/generations"]},
	{"id":"voice","service_kinds":["tts"],"declared_endpoints":["/v1/audio/speech"],"supported_endpoints":[]},
	{"id":"rerank","service_kinds":["rerank"],"supported_endpoints":["/v1/rerank"]}
]}`

func TestModelServicesSyncImmediatelyInvalidatesRawCatalogCache(t *testing.T) {
	calls := 0
	svc := newCodexModelsAPIKeyTestService(&codexModelsHTTPUpstreamStub{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		calls++
		return ordinaryModelsUpstreamResponse(`{"data":[{"id":"chat"}]}`), nil
	}})
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	_, err := svc.FetchOpenAIModelsList(t.Context(), account)
	require.NoError(t, err)
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{SyncedAt: "2026-11-29T01:02:03Z", Models: map[string]UpstreamModelMetadata{"chat": {ID: "chat"}}})
	_, err = svc.FetchOpenAIModelsList(t.Context(), account)
	require.NoError(t, err)
	require.Equal(t, 2, calls)
}

func TestInvalidateUpstreamModelProtocolCatalogOnlyChangesSyncedAccount(t *testing.T) {
	first := &Account{ID: 990031}
	second := &Account{ID: 990032}
	firstKey := modelProtocolCatalogKey(first, "https://first.example/v1/models")
	oldFirstKey := modelProtocolCatalogKey(first, "https://old.example/v1/models")
	secondKey := modelProtocolCatalogKey(second, "https://first.example/v1/models")
	models := map[string][]string{"chat": {APIProtocolResponses}}
	for _, key := range []string{firstKey, oldFirstKey, secondKey} {
		upstreamModelProtocols.store(key, models, nil, time.Now())
	}

	invalidateUpstreamModelProtocolCatalog(first)

	require.Nil(t, upstreamModelProtocols.lookup(t.Context(), firstKey, "chat", time.Now(), nil))
	require.Nil(t, upstreamModelProtocols.lookup(t.Context(), oldFirstKey, "chat", time.Now(), nil))
	require.Equal(t, models["chat"], upstreamModelProtocols.lookup(t.Context(), secondKey, "chat", time.Now(), nil))
}
