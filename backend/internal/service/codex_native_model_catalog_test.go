//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func codexImageCatalogAccount() *Account {
	account := &Account{ID: 19, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{}}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{"gpt-6-astra"},
		Models:          map[string]UpstreamModelMetadata{"gpt-6-astra": {ID: "gpt-6-astra", OutputModalities: []string{"text"}}},
	})
	return account
}

func requireModelServiceRow(t *testing.T, rows []ModelServiceRow, id string) ModelServiceRow {
	t.Helper()
	for _, row := range rows {
		if row.ModelID == id {
			return row
		}
	}
	t.Fatalf("missing service row %q", id)
	return ModelServiceRow{}
}

func TestCodexNativeImageCatalogSeparateFromChatManifest(t *testing.T) {
	account := codexImageCatalogAccount()
	row := requireModelServiceRow(t, AccountModelServiceRows(account), "gpt-image-2")
	require.Equal(t, []string{"images"}, row.ServiceKinds)
	require.Equal(t, "provider_adapter", row.ClassificationSource)
	require.Equal(t, "integrated", row.IntegrationStatus)
	require.True(t, account.IsModelSupported("gpt-image-2"))
	require.True(t, ModelSupportsEndpoint(account, "gpt-image-2", "/v1/images/generations"))
	require.False(t, ModelSupportsEndpoint(account, "gpt-image-2", "/v1/responses"))
	require.Equal(t, []string{"gpt-6-astra"}, account.GetUpstreamModelMetadataSnapshot().CatalogModelIDs)
	require.False(t, catalogEntryIsChat(account, "gpt-image-2", []byte(`{"id":"gpt-image-2"}`)))
}

func TestCodexNativeImageCatalogShowsMappingBlockAndResolvesAliases(t *testing.T) {
	account := codexImageCatalogAccount()
	account.Credentials["model_mapping"] = map[string]any{
		"gpt-6-astra": "gpt-6-astra", "paint": "gpt-image-2.5-flare", "gpt-image-1": "gpt-6-astra",
	}
	rows := AccountModelServiceRows(account)
	row := requireModelServiceRow(t, rows, "gpt-image-2")
	require.Equal(t, "discovered_only", row.IntegrationStatus)
	require.Equal(t, "model_not_allowed", row.BlockingReason)
	require.False(t, account.IsModelSupported("gpt-image-2"))
	alias := requireModelServiceRow(t, rows, "paint")
	require.Equal(t, []string{"images"}, alias.ServiceKinds)
	require.Equal(t, "integrated", alias.IntegrationStatus)
	require.True(t, account.IsModelSupported("paint"))
	for _, row := range rows {
		require.NotEqual(t, "gpt-image-1", row.ModelID, "image-looking names mapped to chat must not be synthesized")
	}
}

func TestCodexNativeImageCatalogAuthorityAndRevocations(t *testing.T) {
	for _, typ := range []string{AccountTypeOAuth, AccountTypeSetupToken, AccountTypeAPIKey} {
		t.Run(typ, func(t *testing.T) {
			account := codexImageCatalogAccount()
			account.Type = typ
			require.Equal(t, typ != AccountTypeAPIKey, account.IsModelSupported("gpt-image-2"))
			account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
				CatalogModelIDs: []string{}, Models: map[string]UpstreamModelMetadata{},
			})
			require.False(t, account.IsModelSupported("gpt-image-2"))
			require.False(t, account.IsModelSupported("arbitrary"))
		})
	}
	account := codexImageCatalogAccount()
	snapshot := *account.GetUpstreamModelMetadataSnapshot()
	snapshot.Models["gpt-image-2"] = UpstreamModelMetadata{ID: "gpt-image-2", SupportedEndpoints: []string{}}
	account.SetUpstreamModelMetadataSnapshot(snapshot)
	row := requireModelServiceRow(t, AccountModelServiceRows(account), "gpt-image-2")
	require.Equal(t, []string{"images"}, row.ServiceKinds)
	require.Empty(t, row.SupportedEndpoints)
	require.NotNil(t, row.SupportedEndpoints)
	require.Equal(t, "discovered_only", row.IntegrationStatus)
	require.False(t, ModelSupportsEndpoint(account, "gpt-image-2", "/v1/images/generations"))
}

func TestDiscoveredImageCatalogUsesExistingAdapterRules(t *testing.T) {
	for _, id := range []string{"gpt-image-2", "grok-imagine-image", "gemini-3.1-flash-image"} {
		t.Run(id, func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
			account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
				CatalogModelIDs: []string{id}, Models: map[string]UpstreamModelMetadata{id: {ID: id}},
			})
			row := requireModelServiceRow(t, AccountModelServiceRows(account), id)
			require.Equal(t, []string{"images"}, row.ServiceKinds)
			require.Equal(t, "provider_adapter", row.ClassificationSource)
			require.True(t, ModelSupportsEndpoint(account, id, "/v1/images/generations"))
			require.False(t, ModelSupportsEndpoint(account, id, "/v1/responses"))
		})
	}
	account := codexImageCatalogAccount()
	snapshot := *account.GetUpstreamModelMetadataSnapshot()
	snapshot.Models["gpt-image-2"] = UpstreamModelMetadata{ID: "gpt-image-2", OutputModalities: []string{"text"}, SupportedEndpoints: []string{"/v1/responses"}, ClassificationSource: "upstream"}
	snapshot.CatalogModelIDs = append(snapshot.CatalogModelIDs, "gpt-image-2")
	account.SetUpstreamModelMetadataSnapshot(snapshot)
	row := requireModelServiceRow(t, AccountModelServiceRows(account), "gpt-image-2")
	require.Equal(t, []string{"chat"}, row.ServiceKinds)
	require.Equal(t, "upstream", row.ClassificationSource)
	require.False(t, ModelSupportsEndpoint(account, "gpt-image-2", "/v1/images/generations"))
}

func TestCodexNativeImageCatalogPassthroughUsesRequestNames(t *testing.T) {
	account := codexImageCatalogAccount()
	account.Extra["openai_passthrough"] = true
	account.Credentials["model_mapping"] = map[string]any{"gpt-image-2": "gpt-6-astra", "paint": "gpt-image-2"}
	row := requireModelServiceRow(t, AccountModelServiceRows(account), "gpt-image-2")
	require.Equal(t, []string{"images"}, row.ServiceKinds)
	require.Equal(t, "integrated", row.IntegrationStatus)
	require.True(t, account.IsModelSupported("gpt-image-2"))
	require.False(t, accountCatalogAllowsModel(account, "paint"))
}

func TestCodexNativeImageCatalogSyncPreservesToolsWithoutPollutingUpstreamIDs(t *testing.T) {
	for _, typ := range []string{AccountTypeOAuth, AccountTypeAPIKey} {
		t.Run(typ, func(t *testing.T) {
			account := codexImageCatalogAccount()
			account.Type = typ
			snapshot, mapping := MergeUpstreamModelCatalogSnapshot(account, UpstreamModelMetadataSnapshot{}, []string{"gpt-6-astra"}, true)
			require.Equal(t, []string{"gpt-6-astra"}, snapshot.CatalogModelIDs)
			require.Equal(t, typ == AccountTypeOAuth, mappingSupportsRequestedModel(mapping, "gpt-image-2"))
		})
	}
	account := codexImageCatalogAccount()
	account.Credentials["model_mapping"] = map[string]any{"paint": "gpt-image-2", "old": "retired", "chat": "gpt-6-astra"}
	snapshot, mapping := MergeUpstreamModelCatalogSnapshot(account, UpstreamModelMetadataSnapshot{}, []string{"gpt-6-astra"}, true)
	require.Equal(t, "gpt-image-2", mapping["paint"])
	require.NotContains(t, mapping, "old")
	require.NotContains(t, mapping, "gpt-image-1", "an explicit allowlist must stay restricted")
	require.NotContains(t, snapshot.CatalogModelIDs, "gpt-image-2")
	_, emptyMapping := MergeUpstreamModelCatalogSnapshot(account, UpstreamModelMetadataSnapshot{}, nil, true)
	require.Empty(t, emptyMapping)
}

func TestCodexNativeImagePickerRespectsCatalogAndEndpointRevocation(t *testing.T) {
	newCodexModelsOAuthCacheServer(t, `{"models":[{"slug":"gpt-6-astra"}]}`)
	svc := &AccountTestService{openaiGatewayService: &OpenAIGatewayService{}}
	for _, emptyCatalog := range []bool{false, true} {
		for _, id := range []string{"paint", "gpt-image-2"} {
			t.Run(id+map[bool]string{true: "/empty", false: "/revoked"}[emptyCatalog], func(t *testing.T) {
				account := newCodexModelsTestAccount()
				account.Credentials["model_mapping"] = map[string]any{id: "gpt-image-2"}
				ids := []string{"gpt-6-astra"}
				if emptyCatalog {
					ids = []string{}
				}
				account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
					CatalogModelIDs: ids,
					Models: map[string]UpstreamModelMetadata{
						"gpt-image-2": {ID: "gpt-image-2", SupportedEndpoints: []string{}},
					},
				})
				models, err := svc.FetchOpenAIAccountModels(context.Background(), account)
				require.NoError(t, err)
				require.NotContains(t, pickerModelIDs(models), id)
			})
		}
	}
}
