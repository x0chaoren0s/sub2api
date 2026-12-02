package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func forwardModelAdmissionFixture(t *testing.T, entry, model, defaultModel string, account *Account) (*httptest.ResponseRecorder, *httpUpstreamRecorder, *OpenAIForwardResult, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	path, body := "/v1/responses", `{"model":"`+model+`","input":"hello","stream":false}`
	switch entry {
	case "embeddings":
		path, body = "/v1/embeddings", `{"model":"`+model+`","input":"hello"}`
	case "chat":
		path, body = "/v1/chat/completions", `{"model":"`+model+`","messages":[{"role":"user","content":"hello"}],"stream":false}`
	case "messages":
		path, body = "/v1/messages", `{"model":"`+model+`","messages":[{"role":"user","content":"hello"}],"max_tokens":16,"stream":false}`
	case "images":
		path, body = "/v1/images/generations", `{"model":"`+model+`","prompt":"draw a square"}`
	case "search":
		path, body = "/v1/alpha/search", `{"model":"`+model+`","query":"synthetic query"}`
	case "image bridge":
		body = `{"model":"` + model + `","input":"draw a square","tools":[{"type":"image_generation","model":"gpt-image-2"}],"stream":false}`
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	response := `{"id":"response","model":"` + model + `","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`
	contentType := "application/json"
	if entry == "embeddings" {
		response = `{"data":[{"embedding":[0.1]}],"usage":{"prompt_tokens":1}}`
	} else if (entry == "chat" || entry == "messages") && openai_compat.ShouldUseResponsesAPI(account.Extra) {
		response = "event: response.completed\ndata: " + `{"type":"response.completed","response":` + response + "}\n\n"
		contentType = "text/event-stream"
	}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       io.NopCloser(strings.NewReader(response)),
	}}
	svc := &OpenAIGatewayService{cfg: structuredInputRetryTestConfig(), httpUpstream: upstream}
	var result *OpenAIForwardResult
	var err error
	switch entry {
	case "embeddings":
		result, err = svc.ForwardEmbeddings(context.Background(), c, account, []byte(body), defaultModel)
	case "chat":
		result, err = svc.ForwardAsChatCompletions(context.Background(), c, account, []byte(body), "", defaultModel)
	case "messages":
		result, err = svc.ForwardAsAnthropic(context.Background(), c, account, []byte(body), "", defaultModel)
	case "images":
		parsed := &OpenAIImagesRequest{Model: model, Endpoint: path, Prompt: "draw a square", ContentType: "application/json"}
		result, err = svc.ForwardImages(context.Background(), c, account, []byte(body), parsed, defaultModel)
	case "search":
		result, err = svc.ForwardAlphaSearch(context.Background(), c, account, []byte(body))
	default:
		result, err = svc.Forward(context.Background(), c, account, []byte(body))
	}
	return rec, upstream, result, err
}

func admissionCatalogAccount(model string, endpoints []string) *Account {
	account := structuredInputRetryTestAccount()
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{model},
		Models: map[string]UpstreamModelMetadata{
			model: {ID: model, SupportedEndpoints: endpoints},
		},
	})
	return account
}

func TestOpenAIForwardModelEndpointAdmissionRejectsBeforeUpstream(t *testing.T) {
	for _, test := range []struct {
		name, entry, model, defaultModel string
		endpoints                        []string
		rawChat, passthrough, native     bool
	}{
		{name: "embedding on chat model", entry: "embeddings", model: "special", endpoints: []string{"/v1/chat/completions"}},
		{name: "chat via responses", entry: "chat", model: "special", endpoints: []string{"/v1/embeddings"}},
		{name: "raw chat", entry: "chat", model: "special", endpoints: []string{"/v1/embeddings"}, rawChat: true},
		{name: "responses", entry: "responses", model: "special", endpoints: []string{"/v1/embeddings"}},
		{name: "responses passthrough", entry: "responses", model: "special", endpoints: []string{"/v1/embeddings"}, passthrough: true},
		{name: "messages via responses", entry: "messages", model: "special", endpoints: []string{"/v1/embeddings"}},
		{name: "messages via raw chat", entry: "messages", model: "special", endpoints: []string{"/v1/embeddings"}, rawChat: true},
		{name: "messages native", entry: "messages", model: "special", endpoints: []string{"/v1/embeddings"}, native: true},
		{name: "messages dispatch mapping", entry: "messages", model: "public", defaultModel: "special", endpoints: []string{"/v1/embeddings"}},
		{name: "images", entry: "images", model: "gpt-image-2", endpoints: []string{"/v1/embeddings"}},
		{name: "search", entry: "search", model: "special", endpoints: []string{"/v1/embeddings"}},
		{name: "explicitly revoked", entry: "embeddings", model: "special", endpoints: []string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			catalogModel := test.model
			if test.defaultModel != "" {
				catalogModel = test.defaultModel
			}
			account := admissionCatalogAccount(catalogModel, test.endpoints)
			if test.rawChat {
				account.Extra[openai_compat.ExtraKeyResponsesSupported] = false
			}
			if test.passthrough {
				account.Extra["openai_passthrough"] = true
			}
			if test.native {
				account.Platform = PlatformZhipu
				account.Credentials["api_protocol"] = APIProtocolAnthropic
				account.Credentials["api_base_urls"] = map[string]any{APIProtocolAnthropic: "http://upstream.example"}
			}
			rec, upstream, result, err := forwardModelAdmissionFixture(t, test.entry, test.model, test.defaultModel, account)
			require.Error(t, err)
			require.Nil(t, result)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Contains(t, gjson.Get(rec.Body.String(), "error.message").String(), "does not support")
			require.Nil(t, upstream.lastReq, "endpoint denial must happen before any upstream request")
		})
	}
}

func TestOpenAIForwardModelEndpointAdmissionRejectsAuthoritativeEmptyCatalog(t *testing.T) {
	for _, entry := range []string{"embeddings", "chat", "responses", "messages"} {
		t.Run(entry, func(t *testing.T) {
			account := admissionCatalogAccount("arbitrary", nil)
			account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{CatalogModelIDs: []string{}})
			rec, upstream, result, err := forwardModelAdmissionFixture(t, entry, "arbitrary", "", account)
			require.Error(t, err)
			require.Nil(t, result)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Nil(t, upstream.lastReq)
		})
	}
}

func TestOpenAIForwardModelEndpointAdmissionUsesMappedTargetOnce(t *testing.T) {
	for _, test := range []struct {
		entry, endpoint, defaultModel string
	}{
		{"embeddings", "/v1/embeddings", ""},
		{"chat", "/v1/chat/completions", ""},
		{"responses", "/v1/responses", ""},
		{"messages", "/v1/messages", ""},
		{"messages", "/v1/messages", "target"},
	} {
		t.Run(test.entry+test.defaultModel, func(t *testing.T) {
			account := admissionCatalogAccount("target", []string{test.endpoint})
			account.Credentials["model_mapping"] = map[string]any{"target": "wrong"}
			if test.defaultModel == "" {
				mapping, ok := account.Credentials["model_mapping"].(map[string]any)
				require.True(t, ok)
				mapping["alias"] = "target"
			}
			rec, upstream, result, err := forwardModelAdmissionFixture(t, test.entry, "alias", test.defaultModel, account)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, http.StatusOK, rec.Code)
			require.NotNil(t, upstream.lastReq)
			require.Equal(t, "target", gjson.GetBytes(upstream.lastBody, "model").String())
		})
	}
}

func TestOpenAIForwardModelEndpointAdmissionPreservesResponsesImageBridge(t *testing.T) {
	account := admissionCatalogAccount("gpt-image-2", []string{"/v1/images/generations"})
	rec, upstream, result, err := forwardModelAdmissionFixture(t, "image bridge", "gpt-image-2", "", account)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, openAIImagesResponsesMainModel, gjson.GetBytes(upstream.lastBody, "model").String())
}

func TestOpenAIForwardModelEndpointAdmissionUsesInitialGlobalCompactTarget(t *testing.T) {
	account := admissionCatalogAccount("normal-chat", []string{"/v1/responses"})
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{"normal-chat", "compact-embedding"},
		Models: map[string]UpstreamModelMetadata{
			"normal-chat":       {ID: "normal-chat", SupportedEndpoints: []string{"/v1/responses"}},
			"compact-embedding": {ID: "compact-embedding", SupportedEndpoints: []string{"/v1/embeddings"}},
		},
	})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := []byte(`{"model":"normal-chat","input":"hello"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", strings.NewReader(string(body)))
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"output":[]}`)),
	}}
	cfg := structuredInputRetryTestConfig()
	cfg.Gateway.OpenAICompactModel = "compact-embedding"
	svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
	result, err := svc.Forward(context.Background(), c, account, body)
	require.Error(t, err)
	require.Nil(t, result)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Nil(t, upstream.lastReq)
}

func TestOpenAIForwardModelEndpointAdmissionDoesNotApplyGrokDefaultMappingTwice(t *testing.T) {
	account := admissionCatalogAccount("grok-latest", []string{"/v1/responses"})
	account.Platform = PlatformGrok
	account.Credentials["model_mapping"] = map[string]any{"alias": "grok-latest"}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	err := requireOpenAIForwardModelEndpoint(c, account, account.GetMappedModel("alias"), false, "/v1/responses")
	require.NoError(t, err)
	require.False(t, c.Writer.Written())
	require.Equal(t, "grok-latest", account.GetMappedModel("alias"))
}

func TestOpenAIForwardModelEndpointAdmissionChecksCompactRetryTarget(t *testing.T) {
	testOpenAIForwardCompactRetryAdmission(t, false)
}

func TestOpenAIForwardModelEndpointAdmissionChecksPassthroughCompactRetryTarget(t *testing.T) {
	testOpenAIForwardCompactRetryAdmission(t, true)
}

func testOpenAIForwardCompactRetryAdmission(t *testing.T, passthrough bool) {
	t.Helper()
	account := admissionCatalogAccount("normal-chat", []string{"/v1/responses"})
	account.Extra["openai_passthrough"] = passthrough
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		CatalogModelIDs: []string{"normal-chat", "compact-embedding"},
		Models: map[string]UpstreamModelMetadata{
			"normal-chat":       {ID: "normal-chat", SupportedEndpoints: []string{"/v1/responses"}},
			"compact-embedding": {ID: "compact-embedding", SupportedEndpoints: []string{"/v1/embeddings"}},
		},
	})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := []byte(`{"model":"normal-chat","input":[{"role":"user","content":"hello"},{"type":"compaction_trigger"}]}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	MarkOpenAINativeCompactionV2(c)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"error":{"code":"context_length_exceeded","message":"context window exceeded"}}`))},
		{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"output":[]}`))},
	}}
	cfg := structuredInputRetryTestConfig()
	cfg.Gateway.OpenAICompactModel = "compact-embedding"
	svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
	result, err := svc.Forward(context.Background(), c, account, body)
	require.Error(t, err)
	require.Nil(t, result)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Len(t, upstream.requests, 1, "compact fallback must pass endpoint admission before retry")
}

func TestOpenAIForwardModelEndpointAdmissionPreservesPassthroughImageIntent(t *testing.T) {
	account := admissionCatalogAccount("gpt-image-2", []string{"/v1/images/generations"})
	account.Extra["openai_passthrough"] = true
	rec, upstream, result, err := forwardModelAdmissionFixture(t, "image bridge", "gpt-image-2", "", account)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.lastBody, "model").String())
}
