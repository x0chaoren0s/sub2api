package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func cloudflareTestAccount() *Account {
	return &Account{ID: 27, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "cf-test-token", "media_provider": "cloudflare",
			"base_url": "https://api.cloudflare.com/client/v4/accounts/0123456789abcdef0123456789abcdef/ai"}}
}

func cloudflareJSONResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "Retry-After": {"17"}},
		Body: io.NopCloser(strings.NewReader(body))}
}

func TestCloudflareCatalogPaginationAndTasks(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		cloudflareJSONResponse(200, `{"success":true,"result":[
			{"name":"@cf/bfl/image","description":"image","task":{"name":"Text-to-Image"}},
			{"name":"@cf/meta/chat","task":{"name":"Text Generation"}},
			{"name":"@cf/old","deprecated":true,"task":{"name":"Text-to-Image"}}],
			"result_info":{"page":1,"per_page":3,"total_pages":2,"total_count":7}}`),
		cloudflareJSONResponse(200, `{"success":true,"result":[
			{"name":"@cf/speech","task":{"name":"Text-to-Speech"}},
			{"name":"@cf/embed","task":{"name":"Text Embeddings"}},
			{"name":"@hf/transcribe","task":{"name":"Automatic Speech Recognition"}},
			{"name":"@cf/mystery","task":{"name":"New Unknown Task"}}],
			"result_info":{"page":2,"total_pages":2}}`),
	}}
	svc := &AccountTestService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
	ids, body, err := svc.fetchCloudflareWorkersAIModelCatalog(context.Background(), cloudflareTestAccount())
	require.NoError(t, err)
	require.Len(t, ids, 6)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "2", upstream.requests[1].URL.Query().Get("page"))
	require.Equal(t, "false", upstream.requests[0].URL.Query().Get("include_deprecated"))
	require.Equal(t, "Bearer cf-test-token", upstream.requests[0].Header.Get("Authorization"))
	_, metadata, err := extractUpstreamModelCatalog(body, false)
	require.NoError(t, err)
	require.Equal(t, []string{"/v1/images/generations"}, metadata["@cf/bfl/image"].SupportedEndpoints)
	require.Equal(t, []string{"image"}, metadata["@cf/bfl/image"].OutputModalities)
	require.Contains(t, metadata["@cf/bfl/image"].PricingLabels, "free_quota")
	require.NotContains(t, metadata["@cf/bfl/image"].PricingLabels, "free")
	require.Equal(t, []string{"chat"}, metadata["@cf/meta/chat"].ServiceKinds)
	require.Empty(t, metadata["@cf/meta/chat"].SupportedEndpoints)
	require.Equal(t, []string{"tts"}, metadata["@cf/speech"].ServiceKinds)
	require.Equal(t, []string{"embeddings"}, metadata["@cf/embed"].ServiceKinds)
	require.Equal(t, []string{"stt"}, metadata["@hf/transcribe"].ServiceKinds)
	require.Empty(t, metadata["@cf/mystery"].ServiceKinds)
	require.Empty(t, metadata["@cf/mystery"].SupportedEndpoints)
}

func TestCloudflareCatalogFailuresAreAtomic(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"business", `{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`, 200},
		{"http", `{"success":false,"errors":[{"message":"forbidden"}]}`, 403},
		{"invalid", `{"success":true,"result":null}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &httpUpstreamRecorder{resp: cloudflareJSONResponse(tc.status, tc.body)}
			svc := &AccountTestService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
			ids, body, err := svc.fetchCloudflareWorkersAIModelCatalog(context.Background(), cloudflareTestAccount())
			require.Error(t, err)
			require.Nil(t, ids)
			require.Nil(t, body)
		})
	}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		cloudflareJSONResponse(200, `{"success":true,"result":[{"name":"@cf/image","task":{"name":"Text-to-Image"}}],"result_info":{"total_pages":2}}`),
		cloudflareJSONResponse(500, `{"success":false}`),
	}}
	svc := &AccountTestService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
	ids, body, err := svc.fetchCloudflareWorkersAIModelCatalog(context.Background(), cloudflareTestAccount())
	require.Error(t, err)
	require.Nil(t, ids)
	require.Nil(t, body)
}

func TestCloudflareCatalogEmptyIsAuthoritative(t *testing.T) {
	for _, result := range []string{`[]`, `[{"name":"@cf/old","deprecated":true}]`} {
		upstream := &httpUpstreamRecorder{resp: cloudflareJSONResponse(200,
			`{"success":true,"result":`+result+`,"result_info":{"total_pages":1}}`)}
		svc := &AccountTestService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
		ids, body, err := svc.fetchCloudflareWorkersAIModelCatalog(context.Background(), cloudflareTestAccount())
		require.NoError(t, err)
		require.NotNil(t, ids)
		require.Empty(t, ids)
		require.JSONEq(t, `{"object":"list","data":[]}`, string(body))
	}
}

func TestCloudflareTaskRefreshDoesNotRestoreOldClassification(t *testing.T) {
	primary := UpstreamModelMetadata{ID: "@cf/model", ClassificationSource: "cloudflare_workers_ai_task",
		DeclaredEndpoints: []string{}, SupportedEndpoints: []string{}}
	old := UpstreamModelMetadata{ID: "@cf/model", ServiceKinds: []string{"chat"}, OutputModalities: []string{"text"},
		InputModalities: []string{"text"}, SupportedEndpoints: []string{"/v1/chat/completions"}}
	merged, _ := mergeUpstreamModelMetadata(primary, old)
	require.Empty(t, merged.ServiceKinds)
	require.Empty(t, merged.OutputModalities)
	require.Empty(t, merged.InputModalities)
	require.Equal(t, []string{}, merged.SupportedEndpoints)
}

func TestCloudflareAccountConfiguration(t *testing.T) {
	account := cloudflareTestAccount()
	require.True(t, isCloudflareWorkersAIAccount(account))
	delete(account.Credentials, "media_provider")
	require.True(t, isCloudflareWorkersAIAccount(account), "official base URL is compatible")
	for _, base := range []string{
		"https://api.cloudflare.com.evil.test/client/v4/accounts/test/ai",
		"http://api.cloudflare.com/client/v4/accounts/test/ai",
		"https://api.cloudflare.com/client/v4/accounts/test/ai?token=x",
		"https://user@api.cloudflare.com/client/v4/accounts/test/ai",
		"https://api.cloudflare.com/client/v4/accounts/test/ai/../../evil",
	} {
		t.Run(base, func(t *testing.T) {
			a := cloudflareTestAccount()
			a.Credentials["base_url"] = base
			_, err := cloudflareWorkersAIBaseURL(a)
			require.Error(t, err)
		})
	}
	account = cloudflareTestAccount()
	delete(account.Credentials, "api_key")
	svc := &AccountTestService{httpUpstream: &httpUpstreamRecorder{}, cfg: upstreamModelSyncTestConfig()}
	_, _, err := svc.fetchCloudflareWorkersAIModelCatalog(context.Background(), account)
	require.ErrorContains(t, err, "token")
}

func TestCloudflareBusinessErrorStatusAndMessages(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"success":false,"errors":[{"code":10000,"message":"authentication rejected"}]}`, 502},
		{`{"success":false,"errors":[{"code":429,"message":"rate limited"}]}`, 429},
	} {
		status, message, failed := cloudflareBusinessError([]byte(tc.body))
		require.True(t, failed)
		require.Equal(t, tc.status, status)
		require.Equal(t, gjson.Get(tc.body, "errors.0.message").String(), message)
	}
}

func cloudflareTestPNG(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	require.NoError(t, png.Encode(&out, img))
	return out.Bytes()
}

func cloudflareForwardTest(t *testing.T, account *Account, body string, response *http.Response) (*OpenAIForwardResult, *httptest.ResponseRecorder, *httpUpstreamRecorder, error) {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	upstream := &httpUpstreamRecorder{resp: response}
	svc := &OpenAIGatewayService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
	parsed, err := svc.ParseOpenAIImagesRequest(c, []byte(body))
	if err != nil {
		return nil, rec, upstream, err
	}
	result, err := svc.ForwardImages(context.Background(), c, account, []byte(body), parsed, "")
	return result, rec, upstream, err
}

func TestCloudflareImagesMappingAndResponses(t *testing.T) {
	for _, binary := range []bool{true, false} {
		t.Run(map[bool]string{true: "png", false: "json"}[binary], func(t *testing.T) {
			account := cloudflareTestAccount()
			proxyID := int64(9)
			account.ProxyID = &proxyID
			account.Proxy = &Proxy{Protocol: "http", Host: "127.0.0.1", Port: 8888}
			account.Credentials["model_mapping"] = map[string]any{"gpt-image-cf": "@cf/black-forest-labs/flux-1-schnell"}
			pngBody := cloudflareTestPNG(t)
			resp := cloudflareJSONResponse(200, `{"success":true,"result":{"image":"`+base64.StdEncoding.EncodeToString(pngBody)+`"}}`)
			if binary {
				resp.Header.Set("Content-Type", "image/png")
				resp.Body = io.NopCloser(bytes.NewReader(pngBody))
			}
			result, rec, upstream, err := cloudflareForwardTest(t, account, `{"model":"gpt-image-cf","prompt":"a cat","n":1,"response_format":"b64_json"}`, resp)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 1, result.ImageCount)
			require.True(t, result.ImageEndpoint)
			require.Equal(t, "@cf/black-forest-labs/flux-1-schnell", result.UpstreamModel)
			require.Equal(t, "gpt-image-cf", result.Model)
			require.Contains(t, upstream.lastReq.URL.Path, "/ai/run/@cf/black-forest-labs/flux-1-schnell")
			require.Equal(t, "http://127.0.0.1:8888", upstream.lastProxyURL)
			require.Equal(t, "Bearer cf-test-token", upstream.lastReq.Header.Get("Authorization"))
			require.JSONEq(t, `{"prompt":"a cat"}`, string(upstream.lastBody))
			require.Equal(t, 200, rec.Code)
			require.Equal(t, base64.StdEncoding.EncodeToString(pngBody), gjson.GetBytes(rec.Body.Bytes(), "data.0.b64_json").String())
		})
	}
}

func TestCloudflareImagesErrorsAndParameterBoundaries(t *testing.T) {
	for _, body := range []string{
		`{"model":"@cf/bfl/image","prompt":"cat","n":2}`,
		`{"model":"@cf/bfl/image","prompt":"cat","stream":true}`,
		`{"model":"@cf/bfl/image","prompt":"cat","quality":"high"}`,
		`{"model":"@cf/bfl/image","prompt":"cat","response_format":"url"}`,
		`{"model":"@cf/bfl/image","prompt":"cat","size":"1024x1024"}`,
		`{"model":"@cf/bfl/image","prompt":"cat","unknown_option":true}`,
		`{"model":"@cf/bfl/image","prompt":"cat","n":1.5}`,
		`{"model":"@cf/bfl/image","prompt":"cat","size":"auto"}`,
	} {
		t.Run(body, func(t *testing.T) {
			result, rec, upstream, err := cloudflareForwardTest(t, cloudflareTestAccount(), body, nil)
			require.Error(t, err)
			require.Nil(t, result)
			require.Empty(t, upstream.requests)
			require.Equal(t, 400, rec.Code)
		})
	}
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"http", `{"success":false,"errors":[{"message":"rate limit"}]}`, 429},
		{"forbidden", `{"success":false,"errors":[{"message":"forbidden"}]}`, 403},
		{"server", `{"success":false,"errors":[{"message":"internal error"}]}`, 500},
		{"business", `{"success":false,"errors":[{"message":"bad input"}]}`, 200},
		{"empty", `{"success":true,"result":{}}`, 200},
		{"fake-image", `{"success":true,"result":{"image":"bm90LWFuLWltYWdl"}}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, rec, _, err := cloudflareForwardTest(t, cloudflareTestAccount(), `{"model":"@cf/bfl/image","prompt":"cat"}`, cloudflareJSONResponse(tc.status, tc.body))
			require.Error(t, err)
			require.Nil(t, result)
			require.GreaterOrEqual(t, rec.Code, 400)
			if tc.status >= 400 {
				require.Equal(t, tc.status, rec.Code)
			}
			require.Equal(t, "17", rec.Header().Get("Retry-After"))
			if message := gjson.Get(tc.body, "errors.0.message").String(); message != "" {
				require.Contains(t, rec.Body.String(), message)
			}
			require.False(t, gjson.GetBytes(rec.Body.Bytes(), "data").Exists())
		})
	}
	t.Run("ordinary account cannot use native ID", func(t *testing.T) {
		account := cloudflareTestAccount()
		account.Credentials["base_url"] = "https://api.openai.com/v1"
		delete(account.Credentials, "media_provider")
		result, _, upstream, err := cloudflareForwardTest(t, account, `{"model":"@cf/bfl/image","prompt":"cat"}`, nil)
		require.Error(t, err)
		require.Nil(t, result)
		require.Empty(t, upstream.requests)
	})
	t.Run("OAuth does not accept native ID", func(t *testing.T) {
		account := cloudflareTestAccount()
		account.Type = AccountTypeOAuth
		result, _, upstream, err := cloudflareForwardTest(t, account, `{"model":"@cf/bfl/image","prompt":"cat"}`, nil)
		require.Error(t, err)
		require.Nil(t, result)
		require.Empty(t, upstream.requests)
	})
	t.Run("missing token does not request upstream", func(t *testing.T) {
		account := cloudflareTestAccount()
		delete(account.Credentials, "api_key")
		result, rec, upstream, err := cloudflareForwardTest(t, account, `{"model":"@cf/bfl/image","prompt":"cat"}`, nil)
		require.ErrorContains(t, err, "token")
		require.Nil(t, result)
		require.Empty(t, upstream.requests)
		require.Equal(t, 502, rec.Code)
	})
	t.Run("edits unsupported", func(t *testing.T) {
		req := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, Model: "@cf/bfl/image", N: 1, Body: []byte(`{"prompt":"cat"}`)}
		_, err := cloudflareImagesRunBody(req, req.Model)
		require.Error(t, err)
	})
	t.Run("sdxl dimensions translated", func(t *testing.T) {
		req := &OpenAIImagesRequest{Endpoint: openAIImagesGenerationsEndpoint, Model: "@cf/stabilityai/stable-diffusion-xl-base-1.0",
			N: 1, Size: "768x1024", ExplicitSize: true, Body: []byte(`{"prompt":"cat","size":"768x1024","seed":7}`)}
		body, err := cloudflareImagesRunBody(req, req.Model)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(body, &decoded))
		require.Equal(t, float64(768), decoded["width"])
		require.Equal(t, float64(1024), decoded["height"])
		require.Equal(t, float64(7), decoded["seed"])
	})
}

func TestCloudflareImageRejectsTruncatedPNG(t *testing.T) {
	imageData := cloudflareTestPNG(t)
	_, err := cloudflareImageResponse(imageData[:33], "image/png")
	require.Error(t, err)
}
