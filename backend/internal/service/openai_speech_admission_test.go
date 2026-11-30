package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSpeechCapabilityAdmissionIsSeparateFromChat(t *testing.T) {
	capability := OpenAIEndpointCapability("audio_speech")
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"openai_capabilities": []any{"audio_speech"}}}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{"voice"},
		Models: map[string]UpstreamModelMetadata{
			"voice": {ID: "voice", ServiceKinds: []string{"tts"}, SupportedEndpoints: []string{"/v1/audio/speech"}},
		},
	})
	require.True(t, account.SupportsOpenAIEndpointCapability(capability))
	require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	require.True(t, modelSupportsOpenAIRequestCapability(context.Background(), account, "voice", false, capability))
	require.False(t, modelSupportsOpenAIRequestCapability(context.Background(), account, "voice", false, OpenAIEndpointCapabilityEmbeddings))
	require.False(t, modelSupportsOpenAIRequestCapability(context.Background(), account, "voice", false, OpenAIEndpointCapabilityChatCompletions))
}

func TestSpeechCapabilityDoesNotUseOAuthOrChatOnlyAccounts(t *testing.T) {
	for _, account := range []*Account{
		{Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"openai_capabilities": []any{"chat_completions"}}},
	} {
		require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapability("audio_speech")))
	}
}

func TestSpeechCompositeRouteHasIndependentEndpoint(t *testing.T) {
	require.Equal(t, "audio_speech", normalizeCompositeRouteEndpoint("audio_speech"))
	require.Equal(t, []string{"/v1/audio/speech"}, compositeRouteAvailabilityEndpoints("audio_speech", UpstreamModelMetadata{}))
}
