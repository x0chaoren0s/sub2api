package service

import (
	"context"
	"errors"
	"slices"
)

// UpstreamModelCatalogPersister is an optional repository capability that saves
// discovery metadata and scheduling restrictions in the same transaction.
type UpstreamModelCatalogPersister interface {
	PersistUpstreamModelCatalog(context.Context, *Account, UpstreamModelMetadataSnapshot, []string, bool) (*Account, error)
}

var ErrUpstreamModelCatalogIdentityChanged = errors.New("upstream model catalog account identity changed")

type upstreamModelCatalogCredentialAccountKey struct{}
type upstreamModelCatalogGrokObservationKey struct{}

// WithUpstreamModelCatalogGrokObservation carries the observation to be saved
// with the model catalog in the repository transaction.
func WithUpstreamModelCatalogGrokObservation(ctx context.Context, observation *GrokCatalogObservation) context.Context {
	return context.WithValue(ctx, upstreamModelCatalogGrokObservationKey{}, observation)
}

// MergeUpstreamModelCatalogGrokObservation returns the changed extra field after
// merging against the account read under the repository's row lock.
func MergeUpstreamModelCatalogGrokObservation(ctx context.Context, current *Account) (map[string]any, error) {
	observation, _ := ctx.Value(upstreamModelCatalogGrokObservationKey{}).(*GrokCatalogObservation)
	if observation == nil {
		return nil, nil
	}
	if current == nil || current.ID <= 0 || current.Platform != PlatformGrok ||
		(observation.Attempt.Scope != nil && observation.Attempt.Scope.AccountID != current.ID) {
		return nil, errGrokCatalogAccountMismatch
	}
	next, changed, err := MergeGrokCatalogObservation(parseGrokObservedModels(current.Extra), *observation)
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, nil
	}
	return map[string]any{grokObservedModelsExtraKey: next}, nil
}

// WithUpstreamModelCatalogCredentialAccount retains the credential account used
// by a shadow discovery request for the transaction's identity check. It never
// copies parent credentials into the shadow or its persisted snapshot.
func WithUpstreamModelCatalogCredentialAccount(ctx context.Context, account *Account) context.Context {
	return context.WithValue(ctx, upstreamModelCatalogCredentialAccountKey{}, account)
}

func UpstreamModelCatalogCredentialAccount(ctx context.Context) *Account {
	account, _ := ctx.Value(upstreamModelCatalogCredentialAccountKey{}).(*Account)
	return account
}

// MergeUpstreamModelCatalogSnapshot uses the account read under the repository's
// row lock, so aliases added while discovery was in flight are not overwritten.
// A nil returned mapping means credentials must remain untouched.
func MergeUpstreamModelCatalogSnapshot(current *Account, snapshot UpstreamModelMetadataSnapshot, modelIDs []string, syncScheduling bool) (UpstreamModelMetadataSnapshot, map[string]string) {
	if !syncScheduling {
		snapshot.CatalogModelIDs = nil
		if previous := current.GetUpstreamModelMetadataSnapshot(); previous != nil {
			snapshot.CatalogModelIDs = slices.Clone(previous.CatalogModelIDs)
		}
		return snapshot, nil
	}

	// dedupeAndSortModelIDs always returns a nonnil slice, including for an
	// authoritative empty response.
	snapshot.CatalogModelIDs = dedupeAndSortModelIDs(modelIDs)
	if current == nil || current.IsCredentialShadow() {
		return snapshot, nil
	}
	listed := make(map[string]bool, len(snapshot.CatalogModelIDs))
	for _, modelID := range snapshot.CatalogModelIDs {
		listed[modelID] = true
	}
	mapping := make(map[string]string, len(snapshot.CatalogModelIDs))
	currentMapping := stringMappingFromRaw(current.Credentials["model_mapping"])
	for source, target := range currentMapping {
		nativeTarget := target
		if current.IsOpenAIPassthroughEnabled() {
			nativeTarget = source
		}
		if listed[target] || codexCatalogAllowsNativeImage(current, nativeTarget, snapshot.CatalogModelIDs) {
			mapping[source] = target
		}
	}
	if len(currentMapping) == 0 && len(snapshot.CatalogModelIDs) > 0 {
		for _, modelID := range codexNativeImageModelIDs(current) {
			mapping[modelID] = modelID
		}
	}
	for _, modelID := range snapshot.CatalogModelIDs {
		if !mappingSupportsRequestedModel(mapping, modelID) {
			mapping[modelID] = modelID
		}
	}
	return snapshot, mapping
}
