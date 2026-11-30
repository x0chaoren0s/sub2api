package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func speechWAVFixture() []byte {
	body := make([]byte, 48)
	copy(body, "RIFF")
	binary.LittleEndian.PutUint32(body[4:], uint32(len(body)-8))
	copy(body[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(body[16:], 16)
	binary.LittleEndian.PutUint16(body[20:], 1)
	binary.LittleEndian.PutUint16(body[22:], 1)
	binary.LittleEndian.PutUint32(body[24:], 24000)
	binary.LittleEndian.PutUint32(body[28:], 48000)
	binary.LittleEndian.PutUint16(body[32:], 2)
	binary.LittleEndian.PutUint16(body[34:], 16)
	copy(body[36:], "data")
	binary.LittleEndian.PutUint32(body[40:], 4)
	return body
}

func runSpeechForward(t *testing.T, status int, contentType string, response []byte, request []byte, endpoints []string) (*httptest.ResponseRecorder, *httpUpstreamRecorder, *OpenAIForwardResult, error) {
	t.Helper()
	c, rec := newTestContext()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", bytes.NewReader(request))
	c.Request.Header.Set("Content-Type", "application/json")
	account := &Account{ID: 88, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://speech.example/v1",
			"model_mapping": map[string]any{"voice-alias": "voice-upstream"}}}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{"voice-upstream"},
		Models:          map[string]UpstreamModelMetadata{"voice-upstream": {ID: "voice-upstream", SupportedEndpoints: endpoints}},
	})
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: status, Body: io.NopCloser(bytes.NewReader(response)),
		Header: http.Header{"Content-Type": []string{contentType}, "Retry-After": []string{"7"}, "X-Request-Id": []string{"speech-request"}},
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	result, err := svc.ForwardSpeech(context.Background(), c, account, request, "")
	return rec, upstream, result, err
}

func TestForwardSpeechPreservesParametersMappingAndAudio(t *testing.T) {
	gin.SetMode(gin.TestMode)
	request := []byte(`{"model":"voice-alias","input":" Hello 世界 ","voice":"original","response_format":"wav","speed":1.25,"instructions":"calm"}`)
	audio := speechWAVFixture()
	rec, upstream, result, err := runSpeechForward(t, 200, "audio/wav", audio, request, []string{"/v1/audio/speech"})
	require.NoError(t, err)
	require.Equal(t, 200, rec.Code)
	require.Equal(t, audio, rec.Body.Bytes())
	require.Equal(t, "audio/wav", rec.Header().Get("Content-Type"))
	require.Equal(t, "https://speech.example/v1/audio/speech", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer synthetic-key", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "voice-upstream", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, " Hello 世界 ", gjson.GetBytes(upstream.lastBody, "input").String())
	require.Equal(t, "original", gjson.GetBytes(upstream.lastBody, "voice").String())
	require.Equal(t, 1.25, gjson.GetBytes(upstream.lastBody, "speed").Float())
	require.Equal(t, "calm", gjson.GetBytes(upstream.lastBody, "instructions").String())
	require.Equal(t, "voice-alias", result.Model)
	require.Equal(t, "voice-upstream", result.UpstreamModel)
	require.Equal(t, "speech-request", result.RequestID)
	require.NotNil(t, result.AudioUsage)
	require.InDelta(t, 10.0/1e6, result.AudioUsage.DurationOrUnits, 1e-12)
	require.Zero(t, result.Usage.InputTokens, "character counts must not pretend to be token counts")
}

func TestForwardSpeechRejectsInvalidRequestsBeforeUpstream(t *testing.T) {
	for _, request := range []string{
		`[]`, `{"model":"voice-alias"}`, `{"model":"voice-alias","input":[]}`,
		`{"model":"voice-alias","input":" "}`, `{"model":"voice-alias","input":"hello","stream":true}`,
		`{"model":"voice-alias","input":"hello","stream":"false"}`,
	} {
		t.Run(request, func(t *testing.T) {
			rec, upstream, result, err := runSpeechForward(t, 200, "audio/wav", speechWAVFixture(), []byte(request), []string{"/v1/audio/speech"})
			require.Error(t, err)
			require.Nil(t, result)
			require.Equal(t, 400, rec.Code)
			require.Nil(t, upstream.lastReq)
		})
	}
}

func TestForwardSpeechHonorsModelEndpointRevocation(t *testing.T) {
	rec, upstream, result, err := runSpeechForward(t, 200, "audio/wav", speechWAVFixture(), []byte(`{"model":"voice-alias","input":"hello"}`), []string{})
	require.Error(t, err)
	require.Nil(t, result)
	require.Equal(t, 400, rec.Code)
	require.Nil(t, upstream.lastReq)
}

func TestForwardSpeechRejectsErrorEnvelopesAndDamagedAudio(t *testing.T) {
	for _, tt := range []struct {
		name, contentType, body string
		status, want            int
	}{
		{"http rate limit", "application/json", `{"error":{"message":"rate limited"}}`, 429, 429},
		{"business rate limit", "audio/mpeg", `{"error":{"code":429,"message":"rate limited"}}`, 200, 429},
		{"business missing status", "application/json", `{"error":{"message":"failed"}}`, 200, 502},
		{"empty", "audio/mpeg", "", 200, 502},
		{"arbitrary bytes", "audio/mpeg", "this is not audio", 200, 502},
		{"truncated tag", "audio/mpeg", "ID3", 200, 502},
		{"json success is not audio", "application/json", `{"success":true}`, 200, 502},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec, _, result, err := runSpeechForward(t, tt.status, tt.contentType, []byte(tt.body), []byte(`{"model":"voice-alias","input":"hello"}`), []string{"/v1/audio/speech"})
			require.Error(t, err)
			require.Nil(t, result)
			require.Equal(t, tt.want, rec.Code)
			require.Equal(t, "7", rec.Header().Get("Retry-After"))
			require.NotEmpty(t, gjson.Get(rec.Body.String(), "error.message").String())
		})
	}
}
