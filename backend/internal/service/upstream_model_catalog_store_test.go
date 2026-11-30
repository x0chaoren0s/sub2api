package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMergeUpstreamModelCatalogGrokObservationMergesLatestState(t *testing.T) {
	scope, err := NewGrokCatalogScope(27, AccountTypeAPIKey, "https://upstream.example/v1/models")
	require.NoError(t, err)
	current := &Account{ID: 27, Platform: PlatformGrok, Type: AccountTypeAPIKey, Extra: map[string]any{
		"unrelated": "keep",
		grokObservedModelsExtraKey: &GrokObservedModelsSnapshot{
			Models: []string{"previous"}, FetchedAt: "2026-11-29T03:00:01Z",
			SuccessStartedAt: "2026-11-29T03:00:00Z", Scope: scope,
			LastAttempt: &GrokCatalogAttempt{
				StartedAt: "2026-11-29T05:00:00Z", FinishedAt: "2026-11-29T05:00:01Z",
				Status: "failed", ErrorCode: "transport", Scope: scope,
			},
		},
	}}
	observation := &GrokCatalogObservation{
		Models: []string{"current"},
		Attempt: GrokCatalogAttempt{
			StartedAt: "2026-11-29T04:00:00Z", FinishedAt: "2026-11-29T04:00:01Z",
			Status: "success", Scope: scope,
		},
	}

	patch, err := MergeUpstreamModelCatalogGrokObservation(WithUpstreamModelCatalogGrokObservation(context.Background(), observation), current)

	require.NoError(t, err)
	require.Len(t, patch, 1)
	merged := parseGrokObservedModels(patch)
	require.NotNil(t, merged)
	require.Equal(t, []string{"current"}, merged.Models)
	require.Equal(t, "2026-11-29T04:00:00Z", merged.SuccessStartedAt)
	require.Equal(t, "failed", merged.LastAttempt.Status)
	require.Equal(t, "2026-11-29T05:00:00Z", merged.LastAttempt.StartedAt)
	require.Equal(t, []string{"previous"}, parseGrokObservedModels(current.Extra).Models)
	require.Equal(t, "keep", current.Extra["unrelated"])
}

func TestMergeUpstreamModelCatalogGrokObservationSkipsAbsentAndUnchanged(t *testing.T) {
	scope, err := NewGrokCatalogScope(27, AccountTypeAPIKey, "https://upstream.example/v1/models")
	require.NoError(t, err)
	current := &Account{ID: 27, Platform: PlatformGrok, Type: AccountTypeAPIKey}
	observation := &GrokCatalogObservation{Models: []string{"current"}, Attempt: GrokCatalogAttempt{
		StartedAt: "2026-11-29T04:00:00Z", FinishedAt: "2026-11-29T04:00:01Z", Status: "success", Scope: scope,
	}}
	previous, _, err := MergeGrokCatalogObservation(nil, *observation)
	require.NoError(t, err)
	current.Extra = map[string]any{grokObservedModelsExtraKey: previous}
	for _, ctx := range []context.Context{
		context.Background(),
		WithUpstreamModelCatalogGrokObservation(context.Background(), nil),
		WithUpstreamModelCatalogGrokObservation(context.Background(), observation),
	} {
		patch, err := MergeUpstreamModelCatalogGrokObservation(ctx, current)
		require.NoError(t, err)
		require.Nil(t, patch)
	}
}

func TestMergeUpstreamModelCatalogGrokObservationRejectsAccountMismatch(t *testing.T) {
	scope, err := NewGrokCatalogScope(27, AccountTypeAPIKey, "https://upstream.example/v1/models")
	require.NoError(t, err)
	observation := &GrokCatalogObservation{Models: []string{"current"}, Attempt: GrokCatalogAttempt{
		StartedAt: "2026-11-29T04:00:00Z", FinishedAt: "2026-11-29T04:00:01Z", Status: "success", Scope: scope,
	}}
	ctx := WithUpstreamModelCatalogGrokObservation(context.Background(), observation)
	for _, current := range []*Account{
		nil,
		{ID: 28, Platform: PlatformGrok},
		{ID: 27, Platform: PlatformOpenAI},
	} {
		patch, err := MergeUpstreamModelCatalogGrokObservation(ctx, current)
		require.ErrorIs(t, err, errGrokCatalogAccountMismatch)
		require.Nil(t, patch)
	}
}

func TestMergeUpstreamModelCatalogSnapshotRetainsLatestValidAliases(t *testing.T) {
	current := &Account{
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"latest-alias": "embed-current",
				"old-alias":    "retired",
				"embed-*":      "embed-current",
			},
		},
	}

	snapshot, mapping := MergeUpstreamModelCatalogSnapshot(current, UpstreamModelMetadataSnapshot{
		Source: "upstream", Models: map[string]UpstreamModelMetadata{"embed-current": {ID: "embed-current"}},
	}, []string{" embed-current ", "chat-current", "embed-current"}, true)

	require.Equal(t, []string{"chat-current", "embed-current"}, snapshot.CatalogModelIDs)
	require.Equal(t, map[string]string{
		"latest-alias": "embed-current",
		"embed-*":      "embed-current",
		"chat-current": "chat-current",
	}, mapping)
	require.Equal(t, "retired", stringMappingFromRaw(current.Credentials["model_mapping"])["old-alias"])
}

func TestMergeUpstreamModelCatalogSnapshotAuthoritativeEmptyStaysEmpty(t *testing.T) {
	current := &Account{Credentials: map[string]any{"model_mapping": map[string]string{"old": "retired"}}}

	snapshot, mapping := MergeUpstreamModelCatalogSnapshot(current, UpstreamModelMetadataSnapshot{}, nil, true)

	require.NotNil(t, snapshot.CatalogModelIDs)
	require.Empty(t, snapshot.CatalogModelIDs)
	require.NotNil(t, mapping)
	require.Empty(t, mapping)
	require.Equal(t, map[string]string{"old": "retired"}, stringMappingFromRaw(current.Credentials["model_mapping"]))
}

func TestMergeUpstreamModelCatalogSnapshotCapabilitiesKeepCurrentCatalog(t *testing.T) {
	for _, tt := range []struct {
		name string
		ids  []string
	}{
		{"unknown", nil},
		{"authoritative empty", []string{}},
		{"latest IDs", []string{"latest"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current := &Account{Credentials: map[string]any{"model_mapping": map[string]string{"manual": "latest"}}}
			current.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{CatalogModelIDs: tt.ids})

			snapshot, mapping := MergeUpstreamModelCatalogSnapshot(current, UpstreamModelMetadataSnapshot{
				CatalogModelIDs: []string{"stale"},
				Models:          map[string]UpstreamModelMetadata{"latest": {ID: "latest"}},
			}, []string{"discovered"}, false)

			require.Equal(t, tt.ids, snapshot.CatalogModelIDs)
			require.Nil(t, mapping)
			require.Contains(t, snapshot.Models, "latest")
		})
	}
}

func TestMergeUpstreamModelCatalogSnapshotNeverAddsShadowCredentials(t *testing.T) {
	parentID := int64(5)
	current := &Account{ParentAccountID: &parentID}

	snapshot, mapping := MergeUpstreamModelCatalogSnapshot(current, UpstreamModelMetadataSnapshot{}, []string{"discovered"}, true)

	require.Equal(t, []string{"discovered"}, snapshot.CatalogModelIDs)
	require.Nil(t, mapping)
	require.Nil(t, current.Credentials)
}
