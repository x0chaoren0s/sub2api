//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenModelListingPreservesOtherSourcesAndBlocksAliases(t *testing.T) {
	hidden := *hiddenModelTestAccount()
	other := *hiddenModelTestAccount()
	other.ID = 2
	other.Extra[ModelServiceDisabledModelsExtraKey] = map[string]any{}
	groupID := int64(17)
	for _, tc := range []struct {
		name     string
		accounts []Account
		want     []string
	}{
		{"one hidden source", []Account{hidden}, []string{"chat"}},
		{"another enabled source", []Account{hidden, other}, []string{"vector", "alias", "chat"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: tc.accounts}}}
			models, err := gateway.FilterHiddenModelServiceIDs(context.Background(), &Group{ID: groupID, Platform: PlatformOpenAI}, "", []string{"vector", "alias", "chat"})
			require.NoError(t, err)
			require.ElementsMatch(t, tc.want, models)
		})
	}
}

func TestPrepareAccountModelServiceStatePreservesInputsAndRestoresMappedTargets(t *testing.T) {
	account := hiddenModelTestAccount()
	patch, mapping, err := PrepareAccountModelServiceState(context.Background(), account, "alias", true)
	require.NoError(t, err)
	require.Nil(t, mapping)
	require.Empty(t, patch[ModelServiceDisabledModelsExtraKey])
	require.True(t, IsModelServiceModelHidden(account, "vector"), "preparing an update must not mutate the account snapshot")
	account.Extra[ModelServiceDisabledModelsExtraKey] = map[string]any{}
	account.Credentials["model_mapping"].(map[string]any)["wild-*"] = "vector"
	patch, mapping, err = PrepareAccountModelServiceState(context.Background(), account, "vector", false)
	require.NoError(t, err)
	account.Extra[ModelServiceDisabledModelsExtraKey] = patch[ModelServiceDisabledModelsExtraKey]
	require.False(t, account.IsModelSupported("wild-123"))
}

func TestHiddenModelCompositeRouteAliasesFollowEndpointTargets(t *testing.T) {
	account := *hiddenModelTestAccount()
	groupID := int64(18)
	route := CompositeModelRoute{ID: 1, GroupID: groupID, PublicModel: "business-vector", UpstreamModel: "vector", TargetPlatform: PlatformOpenAI, Endpoint: CompositeRouteEndpointEmbeddings, MatchType: CompositeRouteMatchExact, Enabled: true}
	gateway := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {account}}}, compositeResolver: NewCompositeRouteResolver(compositeRouteRepoStub{routes: []CompositeModelRoute{route}})}
	models, err := gateway.FilterHiddenModelServiceIDs(context.Background(), &Group{ID: groupID, Platform: PlatformComposite}, "", []string{"business-vector"})
	require.NoError(t, err)
	require.Empty(t, models)
}

func hiddenModelTestAccount() *Account {
	account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{"vector": "vector", "alias": "vector", "chat": "chat"}},
		Extra:       map[string]any{"model_service_disabled_models": map[string]any{"vector": true}},
	}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{"vector", "chat"},
		Models: map[string]UpstreamModelMetadata{
			"vector": {ID: "vector", ServiceKinds: []string{"embeddings"}, SupportedEndpoints: []string{"/v1/embeddings"}},
			"chat":   {ID: "chat", ServiceKinds: []string{"chat"}},
		},
	})
	return account
}

func TestHiddenModelDeniesSchedulingAndMappedAliases(t *testing.T) {
	account := hiddenModelTestAccount()
	require.False(t, account.IsModelSupported("vector"))
	require.False(t, account.IsModelSupported("alias"))
	require.False(t, ModelSupportsEndpoint(account, "vector", "/v1/embeddings"))
	require.False(t, ModelSupportsEndpoint(account, "alias", "/v1/embeddings"))
	require.True(t, account.IsModelSupported("chat"))
	other := hiddenModelTestAccount()
	other.Extra["model_service_disabled_models"] = map[string]any{}
	require.True(t, other.IsModelSupported("vector"), "the same model on another account remains available")
}

func TestHiddenModelRemainsDiscoverableAndSurvivesRefresh(t *testing.T) {
	account := hiddenModelTestAccount()
	row := requireModelServiceRow(t, AccountModelServiceRows(account), "vector")
	body, err := json.Marshal(row)
	require.NoError(t, err)
	require.Contains(t, string(body), `"hidden":true`)
	require.Contains(t, string(body), `"enabled":false`)
	require.Equal(t, "model_disabled", row.BlockingReason)
	snapshot, mapping := MergeUpstreamModelCatalogSnapshot(account, *account.GetUpstreamModelMetadataSnapshot(), []string{"vector", "chat"}, true)
	account.SetUpstreamModelMetadataSnapshot(snapshot)
	account.Credentials["model_mapping"] = map[string]any{}
	for source, target := range mapping {
		account.Credentials["model_mapping"].(map[string]any)[source] = target
	}
	require.False(t, account.IsModelSupported("vector"), "a refresh must not re-enable a hidden model")
	require.False(t, account.IsModelSupported("alias"))
}
