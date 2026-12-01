//go:build unit

package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLegacyCodexManifestClassifiesResponsesDriver(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Source: "upstream", Models: map[string]UpstreamModelMetadata{
			"gpt-6-astra": {ID: "gpt-6-astra", InputModalities: []string{"text", "image"},
				CodexToolCapabilities: map[string]json.RawMessage{"tool_mode": json.RawMessage(`"code_mode_only"`)}},
		},
	})
	row := requireModelServiceRow(t, AccountModelServiceRows(account), "gpt-6-astra")
	require.Equal(t, []string{"chat"}, row.ServiceKinds)
	require.Equal(t, []string{"text"}, row.OutputModalities)
	require.Equal(t, []string{"/v1/responses"}, row.SupportedEndpoints)
	require.Nil(t, row.DeclaredEndpoints, "adapter support must not invent upstream declarations")
	require.Equal(t, "provider_adapter", row.ClassificationSource)
	require.Equal(t, "integrated", row.IntegrationStatus)
	require.True(t, ModelSupportsEndpoint(account, "gpt-6-astra", "/v1/chat/completions"))
	require.False(t, ModelSupportsEndpoint(account, "gpt-6-astra", "/v1/embeddings"))
	stored, _ := account.GetUpstreamModelMetadata("gpt-6-astra")
	require.Nil(t, stored.OutputModalities, "reading the directory must not mutate the persisted snapshot")
	require.Nil(t, stored.SupportedEndpoints)
}

func TestLegacyCodexClassificationKeepsExplicitRestrictions(t *testing.T) {
	for _, test := range []struct {
		name     string
		typ      string
		metadata UpstreamModelMetadata
		kind     string
		callable bool
	}{
		{"API key has no Codex manifest evidence", AccountTypeAPIKey, UpstreamModelMetadata{}, "unknown", false},
		{"revoked endpoint", AccountTypeOAuth, UpstreamModelMetadata{SupportedEndpoints: []string{}}, "chat", false},
		{"explicit audio output", AccountTypeOAuth, UpstreamModelMetadata{OutputModalities: []string{"audio"}}, "audio", false},
		{"explicit unknown purpose", AccountTypeOAuth, UpstreamModelMetadata{ServiceKinds: []string{"unknown"}}, "unknown", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Type: test.typ, Status: StatusActive, Schedulable: true}
			account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{CatalogModelIDs: []string{"driver"}, Models: map[string]UpstreamModelMetadata{"driver": test.metadata}})
			row := requireModelServiceRow(t, AccountModelServiceRows(account), "driver")
			require.Equal(t, []string{test.kind}, row.ServiceKinds)
			require.Equal(t, test.callable, row.IntegrationStatus == "integrated")
			if test.name == "revoked endpoint" {
				require.NotNil(t, row.SupportedEndpoints)
				require.Empty(t, row.SupportedEndpoints)
				require.False(t, ModelSupportsEndpoint(account, "driver", "/v1/responses"))
			}
		})
	}
}

func TestRegistryMetadataPreservesOutputClassification(t *testing.T) {
	for _, test := range []struct {
		output []string
		kind   []string
	}{
		{[]string{"text"}, []string{"chat"}},
		{[]string{"embeddings"}, []string{"embeddings"}},
		{[]string{"image"}, []string{"images"}},
		{[]string{"audio"}, []string{"audio"}},
		{nil, nil},
	} {
		metadata := upstreamMetadataFromModelsDevModel("model", modelsDevModel{Modalities: modelsDevModalities{Input: []string{"text"}, Output: test.output}})
		require.Equal(t, test.output, metadata.OutputModalities)
		require.Equal(t, test.kind, ModelServiceKinds(metadata))
		if test.output != nil {
			require.Equal(t, "models.dev", metadata.ClassificationSource)
		}
		require.Nil(t, metadata.DeclaredEndpoints)
		require.Nil(t, metadata.SupportedEndpoints, "registry purposes are not proof of provider endpoint support")
	}
}
