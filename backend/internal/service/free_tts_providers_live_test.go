//go:build unit

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type freeTTSLiveHTTP struct{ client *http.Client }

func (u *freeTTSLiveHTTP) Do(r *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.client.Do(r)
}

func (u *freeTTSLiveHTTP) DoWithTLS(r *http.Request, proxy string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(r, proxy, accountID, concurrency)
}

// Explicit opt-in: real keyless calls use synthetic text and never run in normal tests.
func TestFreeTTSLiveSyntheticSpeech(t *testing.T) {
	if os.Getenv("ORBIQO_MEDIA_LIVE_PROBE") != "1" {
		t.Skip("set ORBIQO_MEDIA_LIVE_PROBE=1 to call the live free speech sources")
	}
	for _, source := range []struct{ provider, voice string }{
		{"edge-tts", "en-US-AriaNeural"}, {"google-tts", "en"},
	} {
		t.Run(source.provider, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			upstream := &freeTTSLiveHTTP{client: &http.Client{Timeout: 30 * time.Second}}
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"media_provider": source.provider}}
			discovery := &AccountTestService{httpUpstream: upstream}
			ids, raw, err := discovery.fetchFreeTTSModelCatalog(ctx, account)
			require.NoError(t, err)
			require.Contains(t, ids, source.voice)
			_, metadata, err := extractUpstreamModelCatalog(raw, false)
			require.NoError(t, err)
			account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{CatalogModelIDs: ids, Models: metadata})
			body := `{"model":"` + source.voice + `","input":"Orbiqo speech test.","response_format":"mp3"}`
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(body))
			gateway := &OpenAIGatewayService{httpUpstream: upstream}
			result, err := gateway.ForwardSpeech(ctx, c, account, []byte(body), "")
			require.NoError(t, err, "status=%d response=%s", w.Code, w.Body.String())
			require.Equal(t, http.StatusOK, w.Code)
			require.NotNil(t, result.AudioUsage)
			require.NoError(t, validateSpeechAudio(w.Body.Bytes(), w.Header().Get("Content-Type"), "mp3"))
			t.Logf("live catalog=%d voice=%s validated_mp3_bytes=%d", len(ids), source.voice, w.Body.Len())
		})
	}
}
