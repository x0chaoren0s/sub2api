//go:build unit

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type freeTTSStub struct {
	responses []*http.Response
	requests  []*http.Request
	bodies    []string
	proxies   []string
}

func (u *freeTTSStub) Do(req *http.Request, proxy string, _ int64, _ int) (*http.Response, error) {
	u.requests = append(u.requests, req)
	u.proxies = append(u.proxies, proxy)
	body := ""
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		body = string(b)
	}
	u.bodies = append(u.bodies, body)
	if len(u.responses) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	r := u.responses[0]
	u.responses = u.responses[1:]
	return r, nil
}
func (u *freeTTSStub) DoWithTLS(req *http.Request, p string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, p, id, n)
}
func freeTTSResponse(status int, contentType, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {contentType}, "Retry-After": {"45"}}, Body: io.NopCloser(strings.NewReader(body))}
}
func freeTTSAccount(provider string) *Account {
	return &Account{ID: 29, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 2, Credentials: map[string]any{"media_provider": provider, "api_key": "must-not-leak"}}
}
func freeTTSAudio() []byte { b := make([]byte, 417); copy(b, []byte{0xff, 0xfb, 0x90, 0}); return b }

func TestFreeTTSCatalogDynamic(t *testing.T) {
	for _, tc := range []struct{ provider, body, id, source string }{
		{"edge-tts", `[{"ShortName":"en-US-AriaNeural","FriendlyName":"Aria","Locale":"en-US","Gender":"Female"}]`, "en-US-AriaNeural", "edge-tts.voices"},
		{"google-tts", `<div data-language-code="nottts"></div><script>var AF_dataServiceRequests={'ds:43':{id:'ycyxUb',request:[]}}; AF_initDataCallback({key: 'ds:43', hash: '1', data:[[["en",200],["zh-CN",200]]], sideChannel: {}});</script>`, "en", "google-tts.languages"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			u := &freeTTSStub{responses: []*http.Response{freeTTSResponse(200, "application/json", tc.body)}}
			s := &AccountTestService{httpUpstream: u}
			ids, raw, err := s.fetchFreeTTSModelCatalog(context.Background(), freeTTSAccount(tc.provider))
			require.NoError(t, err)
			require.Contains(t, ids, tc.id)
			_, metadata, err := extractUpstreamModelCatalog(raw, false)
			require.NoError(t, err)
			require.Equal(t, []string{"tts"}, metadata[tc.id].ServiceKinds)
			require.Equal(t, []string{"text"}, metadata[tc.id].InputModalities)
			require.Equal(t, []string{"speech"}, metadata[tc.id].OutputModalities)
			require.Equal(t, []string{"/v1/audio/speech"}, metadata[tc.id].SupportedEndpoints)
			require.Equal(t, tc.source, metadata[tc.id].ClassificationSource)
			require.Empty(t, u.requests[0].Header.Get("Authorization"))
			require.NotContains(t, ids, "auto")
			require.NotContains(t, ids, "nottts")
		})
	}
}
func TestFreeTTSCatalogFailsWithoutLiveData(t *testing.T) {
	for _, tc := range []struct {
		provider string
		status   int
		body     string
	}{{"edge-tts", 429, `{"error":"limited"}`}, {"edge-tts", 200, `{}`}, {"edge-tts", 200, `null`}, {"edge-tts", 200, `[{"ShortName":"bad'voice"}]`}, {"google-tts", 200, `<html>captcha</html>`}, {"google-tts", 503, "unavailable"}} {
		t.Run(tc.provider+tc.body, func(t *testing.T) {
			u := &freeTTSStub{responses: []*http.Response{freeTTSResponse(tc.status, "application/json", tc.body)}}
			s := &AccountTestService{httpUpstream: u}
			ids, raw, err := s.fetchFreeTTSModelCatalog(context.Background(), freeTTSAccount(tc.provider))
			require.Error(t, err)
			require.Empty(t, ids)
			require.Empty(t, raw)
		})
	}
}

func TestFreeTTSEmptyVoiceCatalogRetiresOldVoices(t *testing.T) {
	u := &freeTTSStub{responses: []*http.Response{freeTTSResponse(200, "application/json", `[]`)}}
	s := &AccountTestService{httpUpstream: u}
	ids, raw, err := s.fetchFreeTTSModelCatalog(context.Background(), freeTTSAccount("edge-tts"))
	require.NoError(t, err)
	require.NotNil(t, ids)
	require.Empty(t, ids)
	require.JSONEq(t, `{"object":"list","data":[]}`, string(raw))
}
func TestFreeTTSEdgeSynthesisPreservesTextAndSecrets(t *testing.T) {
	u := &freeTTSStub{responses: []*http.Response{freeTTSResponse(200, "text/html", `params_AbusePreventionHelper = [123,"token",3600];`), freeTTSResponse(200, "audio/mpeg", string(freeTTSAudio()))}}
	u.responses[0].Header.Add("Set-Cookie", "test=synthetic; Path=/")
	s := &OpenAIGatewayService{httpUpstream: u}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	input := "你好 <&> ' \""
	body, _ := json.Marshal(map[string]any{"model": "alias", "input": input, "voice": "en-US-AriaNeural", "speed": 1.25})
	result, err := s.forwardFreeTTSAudio(context.Background(), c, freeTTSAccount("edge-tts"), body, "en-US-AriaNeural")
	require.NoError(t, err)
	require.Equal(t, 200, w.Code)
	require.Equal(t, freeTTSAudio(), w.Body.Bytes())
	require.Equal(t, "audio/mpeg", w.Header().Get("Content-Type"))
	require.Equal(t, "tts", result.AudioUsage.Mode)
	require.InDelta(t, float64(len([]rune(input)))/1e6, result.AudioUsage.DurationOrUnits, 1e-12)
	require.Zero(t, result.Usage.InputTokens)
	require.Contains(t, u.bodies[1], "rate%3D%2725.00%25%27")
	require.Contains(t, u.bodies[1], "%26lt%3B%26amp%3B%26gt%3B")
	require.Equal(t, "test=synthetic", u.requests[1].Header.Get("Cookie"))
	for _, r := range u.requests {
		require.Empty(t, r.Header.Get("Authorization"))
	}
}
func TestFreeTTSGoogleSynthesisBatchAndOriginalText(t *testing.T) {
	inner, _ := json.Marshal([]string{base64.StdEncoding.EncodeToString(freeTTSAudio())})
	row, _ := json.Marshal([]any{[]any{"wrb.fr", "jQ1olc", string(inner), nil}})
	u := &freeTTSStub{responses: []*http.Response{freeTTSResponse(200, "text/html", `{"FdrFJe":"sid","cfb2h":"build"}`), freeTTSResponse(200, "application/json", ")]}'\n\n"+string(row))}}
	s := &OpenAIGatewayService{httpUpstream: u}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	body := []byte(`{"model":"en","input":"A, <B> + C!"}`)
	result, err := s.forwardFreeTTSAudio(context.Background(), c, freeTTSAccount("google-tts"), body, "en")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, freeTTSAudio(), w.Body.Bytes())
	require.Equal(t, "jQ1olc", u.requests[1].URL.Query().Get("rpcids"))
	require.Contains(t, u.bodies[1], "A%2C")
	require.Contains(t, u.bodies[1], "%2B")
	require.Equal(t, "sid", u.requests[1].URL.Query().Get("f.sid"))
	for _, r := range u.requests {
		require.Empty(t, r.Header.Get("Authorization"))
	}
}
func TestFreeTTSRejectsUnsupportedParameters(t *testing.T) {
	for _, tc := range []struct{ provider, body string }{{"edge-tts", `{"input":"test","voice":"other"}`}, {"edge-tts", `{"input":"test","response_format":"wav"}`}, {"google-tts", `{"input":"test","speed":1.5}`}, {"edge-tts", `{"input":"test","stream":true}`}, {"edge-tts", `{"input":"test","speed":0}`}} {
		t.Run(tc.body+tc.provider, func(t *testing.T) {
			u := &freeTTSStub{}
			s := &OpenAIGatewayService{httpUpstream: u}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			r, err := s.forwardFreeTTSAudio(context.Background(), c, freeTTSAccount(tc.provider), []byte(tc.body), "en")
			require.Error(t, err)
			require.Nil(t, r)
			require.Equal(t, 400, w.Code)
			require.Empty(t, u.requests)
		})
	}
}
func TestFreeTTSFailuresCannotBecomeSuccess(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		typ, body string
		want      int
	}{{"429", 429, "application/json", `{"error":{"message":"limited"}}`, 429}, {"business", 200, "application/json", `{"error":{"message":"limited","code":503}}`, 503}, {"unknown", 200, "application/json", `{"error":{"message":"limited"}}`, 502}, {"empty", 200, "audio/mpeg", "", 502}, {"broken", 200, "audio/mpeg", "broken", 502}, {"html", 200, "text/html", "captcha", 502}} {
		t.Run(tc.name, func(t *testing.T) {
			u := &freeTTSStub{responses: []*http.Response{freeTTSResponse(200, "text/html", `params_AbusePreventionHelper=[123,"token",3600];`), freeTTSResponse(tc.status, tc.typ, tc.body)}}
			s := &OpenAIGatewayService{httpUpstream: u}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			r, err := s.forwardFreeTTSAudio(context.Background(), c, freeTTSAccount("edge-tts"), []byte(`{"model":"en","input":"test"}`), "en-US-AriaNeural")
			require.Error(t, err)
			require.Nil(t, r)
			require.Equal(t, tc.want, w.Code)
			require.Contains(t, w.Header().Get("Content-Type"), "application/json")
			require.Equal(t, "45", w.Header().Get("Retry-After"))
		})
	}
}
