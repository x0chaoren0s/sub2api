package service

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

func accountModelServiceTarget(account *Account, model string) string {
	if account.IsOpenAIPassthroughEnabled() {
		return model
	}
	return account.GetMappedModel(model)
}

// Codex's manifest lists Responses drivers, while image_generation uses a
// separate tool model. Keep these local adapter choices out of upstream IDs.
func codexNativeImageModelIDs(account *Account) []string {
	if !account.IsOpenAIOAuthLike() {
		return nil
	}
	ids := make([]string, 0)
	for _, model := range openai.DefaultModels {
		if IsGPTImageGenerationModel(model.ID) && IsGPTImageGenerationModel(accountModelServiceTarget(account, model.ID)) {
			ids = append(ids, model.ID)
		}
	}
	for id := range account.GetModelMapping() {
		if !strings.Contains(id, "*") && IsGPTImageGenerationModel(accountModelServiceTarget(account, id)) {
			ids = append(ids, id)
		}
	}
	return dedupeAndSortModelIDs(ids)
}

func codexCatalogAllowsNativeImage(account *Account, target string, catalogIDs []string) bool {
	return account.IsOpenAIOAuthLike() && len(catalogIDs) > 0 && IsGPTImageGenerationModel(target)
}

func accountModelServiceMetadata(account *Account, model string) UpstreamModelMetadata {
	target := accountModelServiceTarget(account, model)
	metadata, known := account.GetUpstreamModelMetadata(target)
	if !known {
		metadata, known = account.GetUpstreamModelMetadata(normalizeRequestedModelForLookup(account.Platform, target))
	}
	metadata.ID = model
	// An explicit purpose takes precedence over the model name. An explicit
	// endpoint revocation remains present even when the adapter identifies images.
	if len(ModelServiceKinds(metadata)) > 0 {
		return metadata
	}
	imageAdapter := account.IsOpenAI() && (isOpenAIImageGenerationModel(target) ||
		account.Type == AccountTypeAPIKey && isGeminiCompatibleImageModel(target)) ||
		account.IsGrok() && isGrokImageGenerationModel(target)
	if !imageAdapter {
		// Older Codex snapshots predate purpose fields. Entries discovered in
		// that manifest are Responses drivers, unlike arbitrary API-key IDs.
		if known && account.IsOpenAIOAuthLike() && !isCodexDedicatedMediaModel(target) {
			metadata.ServiceKinds = []string{"chat"}
			metadata.OutputModalities = []string{"text"}
			if metadata.SupportedEndpoints == nil && metadata.DeclaredEndpoints == nil {
				metadata.SupportedEndpoints = []string{"/v1/responses"}
			}
			metadata.ClassificationSource = "provider_adapter"
		}
		return metadata
	}
	metadata.ServiceKinds = []string{"images"}
	metadata.InputModalities = []string{"text", "image"}
	metadata.OutputModalities = []string{"image"}
	if metadata.SupportedEndpoints == nil {
		metadata.SupportedEndpoints = []string{"/v1/images/generations", "/v1/images/edits"}
	}
	metadata.ClassificationSource = "provider_adapter"
	return metadata
}
