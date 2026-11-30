package service

import ()

func accountModelServiceTarget(account *Account, model string) string {
	if account.IsOpenAIPassthroughEnabled() {
		return model
	}
	return account.GetMappedModel(model)
}

// Codex's manifest lists Responses drivers, while image_generation uses a
// separate tool model. Keep these local adapter choices out of upstream IDs.

func accountModelServiceMetadata(account *Account, model string) UpstreamModelMetadata {
	target := accountModelServiceTarget(account, model)
	metadata, known := account.GetUpstreamModelMetadata(target)
	if !known {
		metadata, _ = account.GetUpstreamModelMetadata(normalizeRequestedModelForLookup(account.Platform, target))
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
