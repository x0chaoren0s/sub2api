//go:build unit

package service

import (
	"context"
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

func TestModelServicesPublicCatalogFiltersUnimplementedRawEntries(t *testing.T) {
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	body, err := projectAccountModelsBody([]byte(modelServicesMixedCatalog), account, nil, false)
	require.NoError(t, err)
	require.Contains(t, string(body), `"id":"legacy"`)
	require.Contains(t, string(body), `"id":"chat"`)
	require.Contains(t, string(body), `"id":"embedding"`)
	require.Contains(t, string(body), `"id":"image"`)
	require.NotContains(t, string(body), `"id":"voice"`)
	require.NotContains(t, string(body), `"id":"rerank"`)
}

func TestModelServicesCodexConversionRejectsNonChatRawMetadata(t *testing.T) {
	body := convertOpenAIModelListToCodexManifestForAccount([]byte(modelServicesMixedCatalog), newCodexModelsAPIKeyTestAccount("https://models.example/v1"))
	require.ElementsMatch(t, []string{"legacy", "chat"}, codexManifestModelSlugs(t, body))
	body = convertOpenAIModelListToCodexManifest([]byte(`{"data":[{"id":"voice","supported_endpoints":[]}]}`))
	require.JSONEq(t, `{"models":[]}`, string(body))
}

func TestModelServicesConfiguredCodexCatalogRejectsNonChatSnapshot(t *testing.T) {
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	account.Credentials["model_mapping"] = map[string]any{"public": "embedding"}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{"embedding"},
		Models:          map[string]UpstreamModelMetadata{"embedding": {ID: "embedding", ServiceKinds: []string{"embeddings"}, SupportedEndpoints: []string{"/v1/embeddings"}}},
	})
	body, err := buildCodexModelsManifestForAccounts(PlatformOpenAI, []string{"public"}, []Account{*account}, nil, nil, true)
	require.NoError(t, err)
	require.Empty(t, codexManifestModelSlugs(t, body))
}

func TestModelServicesSchedulerUsesRequestedEndpoint(t *testing.T) {
	account := &Account{ID: 99333, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"openai_capabilities": []any{"chat_completions", "embeddings"}}}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{"m": {ID: "m", ServiceKinds: []string{"embeddings"}, SupportedEndpoints: []string{"/v1/embeddings"}}},
	})
	scheduler := &defaultOpenAIAccountScheduler{}
	for _, tt := range []struct {
		name       string
		capability OpenAIEndpointCapability
		want       bool
	}{{"default chat", "", false}, {"responses", OpenAIEndpointCapabilityResponses, false}, {"embeddings", OpenAIEndpointCapabilityEmbeddings, true}} {
		t.Run(tt.name, func(t *testing.T) {
			ok, _ := scheduler.isAccountRequestCompatibleReason(context.Background(), account, OpenAIAccountScheduleRequest{RequestedModel: "m", RequiredCapability: tt.capability})
			require.Equal(t, tt.want, ok)
			require.Equal(t, tt.want, isOpenAICompatibleAccountEligibleForRequestBeforeProfit(context.Background(), account, PlatformOpenAI, "m", false, tt.capability))
		})
	}
}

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

func TestModelServicesAccountTestPickerExcludesSpecializedNonImageModels(t *testing.T) {
	gateway := newCodexModelsAPIKeyTestService(&codexModelsHTTPUpstreamStub{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		return ordinaryModelsUpstreamResponse(modelServicesMixedCatalog), nil
	}})
	svc := &AccountTestService{openaiGatewayService: gateway}
	models, err := svc.FetchOpenAIAccountModels(t.Context(), newCodexModelsAPIKeyTestAccount("https://models.example/v1"))
	require.NoError(t, err)
	var ids []string
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	require.ElementsMatch(t, []string{"legacy", "chat", "image"}, ids)
}

func TestModelServicesCodexCatalogExcludesImageThroughResponses(t *testing.T) {
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	body := convertOpenAIModelListToCodexManifestForAccount([]byte(`{"data":[
		{"id":"image-driver","output_modalities":["image"],"service_kinds":["images"],"supported_endpoints":["/v1/responses"]},
		{"id":"chat","output_modalities":["text"],"supported_endpoints":["/v1/responses"]}
	]}`), account)
	require.Equal(t, []string{"chat"}, codexManifestModelSlugs(t, body))
}

func TestModelServicesAccountTestRejectsEmbeddingBeforeUpstream(t *testing.T) {
	upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(http.StatusBadRequest, `{"error":{"message":"unexpected upstream call"}}`)}}
	svc := &AccountTestService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{"embedding": {ID: "embedding", ServiceKinds: []string{"embeddings"}, SupportedEndpoints: []string{"/v1/embeddings"}}},
	})
	c, recorder := newTestContext()
	_ = svc.testOpenAIAccountConnection(c, account, "embedding", "synthetic test", AccountTestModeDefault)
	require.Empty(t, upstream.requests)
	require.Contains(t, recorder.Body.String(), "endpoint")
}

func TestModelServicesAvailableCatalogExcludesDiscoveredOnlyAndKeepsUsableKinds(t *testing.T) {
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	account.Credentials["model_mapping"] = map[string]any{"chat": "chat", "embed": "embedding", "voice": "voice"}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{"chat", "embedding", "voice"},
		Models: map[string]UpstreamModelMetadata{
			"chat":      {ID: "chat", SupportedEndpoints: []string{"/v1/responses"}},
			"embedding": {ID: "embedding", SupportedEndpoints: []string{"/v1/embeddings"}},
			"voice":     {ID: "voice", ServiceKinds: []string{"tts"}, SupportedEndpoints: []string{}},
		},
	})
	groupID := int64(990011)
	svc := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {*account}}}}
	require.ElementsMatch(t, []string{"chat", "embed"}, svc.GetAvailableModels(t.Context(), &groupID, PlatformOpenAI))
}

func TestModelServicesAvailableCatalogDoesNotResurrectDefaultsAfterEmptySync(t *testing.T) {
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{CatalogModelIDs: []string{}})
	groupID := int64(990012)
	svc := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {*account}}}}
	models := svc.GetAvailableModels(t.Context(), &groupID, PlatformOpenAI)
	require.NotNil(t, models)
	require.Empty(t, models)
}

func TestModelServicesResponsesImageIntentKeepsImageBridgeAtScheduler(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "advanced"}[advanced], func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			account := Account{ID: 990080, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1,
				Extra: map[string]any{"openai_responses_supported": true}}
			account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
				Models: map[string]UpstreamModelMetadata{"image-driver": {ID: "image-driver", ServiceKinds: []string{"images"}, SupportedEndpoints: []string{"/v1/images/generations"}}},
			})
			svc := newOpenAICompactionSchedulerTestService([]Account{account}, advanced)
			ctx := WithOpenAIImageGenerationIntent(t.Context())
			selection, _, err := svc.SelectAccountWithSchedulerForCapability(ctx, nil, "", "", "image-driver", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, false, false, false)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.Equal(t, account.ID, selection.Account.ID)
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
			selection, _, err = svc.SelectAccountWithSchedulerForCapability(t.Context(), nil, "", "", "image-driver", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, false, false, false)
			require.Error(t, err)
			require.Nil(t, selection)
		})
	}
}

func TestModelServicesCompositeRouteStopsAdvertisingRetiredTarget(t *testing.T) {
	groupID := int64(990090)
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{"current"}, Models: map[string]UpstreamModelMetadata{"current": {ID: "current"}},
	})
	route := CompositeModelRoute{ID: 1, GroupID: groupID, PublicModel: "business-model", UpstreamModel: "retired",
		TargetPlatform: PlatformOpenAI, Endpoint: CompositeRouteEndpointResponses, MatchType: CompositeRouteMatchExact, Enabled: true}
	svc := &GatewayService{
		accountRepo:       &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {*account}}},
		compositeResolver: NewCompositeRouteResolver(compositeRouteRepoStub{routes: []CompositeModelRoute{route}}),
	}
	models, err := svc.GetCompositeRouteModels(t.Context(), &groupID, CompositeRouteEndpointResponses, false)
	require.NoError(t, err)
	require.Empty(t, models)
	models, err = svc.GetCompositeRouteModels(t.Context(), &groupID, "", true)
	require.NoError(t, err)
	require.Empty(t, models)
	body, err := buildCodexModelsManifestForAccounts(PlatformComposite, []string{route.PublicModel}, []Account{*account}, &Group{ID: groupID, Platform: PlatformComposite}, []CompositeModelRoute{route}, true)
	require.NoError(t, err)
	require.Empty(t, codexManifestModelSlugs(t, body))
	routes, err := svc.compositeResolver.repo.ListByGroup(t.Context(), groupID, true)
	require.NoError(t, err)
	require.Equal(t, []CompositeModelRoute{route}, routes, "discovery must preserve the route definition")
}

func TestModelServicesCompositeRouteRequiresUsableSourceAccount(t *testing.T) {
	groupID := int64(990095)
	route := CompositeModelRoute{ID: 1, GroupID: groupID, PublicModel: "business-model", UpstreamModel: "target",
		TargetPlatform: PlatformOpenAI, Endpoint: CompositeRouteEndpointResponses, MatchType: CompositeRouteMatchExact, Enabled: true}
	allowed := Account{ID: 990096, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{"target": "target"}}}
	blocked := Account{ID: 990097, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{"other": "other"}}}
	for _, tt := range []struct {
		name     string
		accounts []Account
		want     []string
	}{
		{"no source", nil, []string{}},
		{"wrong platform", []Account{{ID: 990098, Platform: PlatformAnthropic}}, []string{}},
		{"mapping denies target", []Account{blocked}, []string{}},
		{"allowed target", []Account{allowed}, []string{"business-model"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := &GatewayService{
				accountRepo:       &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: tt.accounts}},
				compositeResolver: NewCompositeRouteResolver(compositeRouteRepoStub{routes: []CompositeModelRoute{route}}),
			}
			for _, endpoint := range []string{"", CompositeRouteEndpointResponses} {
				models, err := svc.GetCompositeRouteModels(t.Context(), &groupID, endpoint, endpoint == "")
				require.NoError(t, err)
				require.Equal(t, tt.want, models)
			}
			routes, err := svc.compositeResolver.repo.ListByGroup(t.Context(), groupID, true)
			require.NoError(t, err)
			require.Equal(t, []CompositeModelRoute{route}, routes)
		})
	}
}

func TestModelServicesSchedulerRechecksRevokedMetadataBeforeReturning(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		for _, acquired := range []bool{false, true} {
			name := map[bool]string{false: "legacy", true: "advanced"}[advanced] + map[bool]string{false: "/wait", true: "/acquired"}[acquired]
			t.Run(name, func(t *testing.T) {
				resetOpenAIAdvancedSchedulerSettingCacheForTest()
				groupID := int64(990100)
				stale := &Account{ID: 990101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}}
				stale.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{"m": {ID: "m", SupportedEndpoints: []string{"/v1/responses"}}}})
				revoked := *stale
				revoked.Extra = map[string]any{}
				revoked.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{"m": {ID: "m", SupportedEndpoints: []string{}}}})
				backup := &Account{ID: 990102, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 10, GroupIDs: []int64{groupID}}
				svc := newOpenAICompactionSchedulerTestService([]Account{revoked, *backup}, advanced)
				svc.cfg.Gateway.Scheduling.LoadBatchEnabled = true
				svc.schedulerSnapshot = &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
					snapshotAccounts: []*Account{stale, backup}, accountsByID: map[int64]*Account{stale.ID: stale, backup.ID: backup},
				}}
				svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{stale.ID: acquired, backup.ID: acquired}})
				selection, _, err := svc.SelectAccountWithSchedulerForCapability(t.Context(), &groupID, "", "", "m", nil, OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityChatCompletions, false, false, false)
				require.NoError(t, err)
				require.NotNil(t, selection)
				require.Equal(t, backup.ID, selection.Account.ID)
				if selection.ReleaseFunc != nil {
					selection.ReleaseFunc()
				}
			})
		}
	}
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
