package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestBuildOpenAIEmbeddingsURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		base string
		want string
	}{
		{"bare domain", "https://api.openai.com", "https://api.openai.com/v1/embeddings"},
		{"bare /v1", "https://api.openai.com/v1", "https://api.openai.com/v1/embeddings"},
		{"already embeddings", "https://api.openai.com/v1/embeddings", "https://api.openai.com/v1/embeddings"},
		{"third-party versioned path", "https://open.bigmodel.cn/api/paas/v4", "https://open.bigmodel.cn/api/paas/v4/embeddings"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, buildOpenAIEmbeddingsURL(tt.base))
		})
	}
}

func TestForwardEmbeddings_APIKeyPassthroughRecordsUsageAndBatchInput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	reqBody := []byte(`{
		"model":"nowledge-embedding",
		"input":["hello","world"],
		"encoding_format":"float",
		"dimensions":256,
		"input_type":"document",
		"user":"synthetic-test",
		"provider":{"sort":"price"}
	}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader(reqBody))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"emb-rid"},
		},
		Body: io.NopCloser(strings.NewReader(`{
			"object":"list",
			"data":[
				{"object":"embedding","index":0,"embedding":[0.1,0.2]},
				{"object":"embedding","index":1,"embedding":[0.3,0.4]}
			],
			"model":"jina-embeddings-v5-text-small",
			"usage":{"prompt_tokens":13,"total_tokens":13}
		}`)),
	}}
	svc := &OpenAIGatewayService{
		cfg:          &config.Config{},
		httpUpstream: upstream,
	}
	account := &Account{
		ID:       42,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "sk-test",
			"base_url": "https://api.jina.ai",
			"model_mapping": map[string]any{
				"nowledge-embedding": "jina-embeddings-v5-text-small",
			},
		},
	}

	result, err := svc.ForwardEmbeddings(context.Background(), c, account, reqBody, "")

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, result)
	require.Equal(t, "emb-rid", result.RequestID)
	require.Equal(t, "nowledge-embedding", result.Model)
	require.Equal(t, "jina-embeddings-v5-text-small", result.BillingModel)
	require.Equal(t, "jina-embeddings-v5-text-small", result.UpstreamModel)
	require.Equal(t, 13, result.Usage.InputTokens)
	require.Equal(t, 0, result.Usage.OutputTokens)
	require.Equal(t, "https://api.jina.ai/v1/embeddings", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer sk-test", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "jina-embeddings-v5-text-small", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, int64(2), gjson.GetBytes(upstream.lastBody, "input.#").Int())
	require.Equal(t, "hello", gjson.GetBytes(upstream.lastBody, "input.0").String())
	require.Equal(t, "world", gjson.GetBytes(upstream.lastBody, "input.1").String())
	require.Equal(t, "float", gjson.GetBytes(upstream.lastBody, "encoding_format").String())
	require.Equal(t, int64(256), gjson.GetBytes(upstream.lastBody, "dimensions").Int())
	require.Equal(t, "document", gjson.GetBytes(upstream.lastBody, "input_type").String())
	require.Equal(t, "synthetic-test", gjson.GetBytes(upstream.lastBody, "user").String())
	require.Equal(t, "price", gjson.GetBytes(upstream.lastBody, "provider.sort").String())
}

func TestForwardEmbeddings_AccessStateUsesTypedFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	reqBody := []byte(`{"model":"text-embedding-3-small","input":"hello"}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader(reqBody))

	upstreamBody := []byte(`{"error":{"code":"deactivated_workspace","message":"Workspace is deactivated"}}`)
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusForbidden,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_embeddings_access_state"},
		},
		Body: io.NopCloser(bytes.NewReader(upstreamBody)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID:       43,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "sk-test",
		},
	}

	result, err := svc.ForwardEmbeddings(context.Background(), c, account, reqBody, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusForbidden, failoverErr.StatusCode)
	require.Equal(t, GatewayFailureStageAccountAuth, failoverErr.Stage)
	require.Equal(t, GatewayFailureScopeAccount, failoverErr.Scope)
	require.Equal(t, OpenAIUpstreamAccessStateReason, failoverErr.Reason)
	require.Equal(t, NextAccountRetry, failoverErr.NextAccountAction)
	require.Equal(t, http.StatusBadGateway, failoverErr.ClientStatusCode)
	require.Equal(t, openAIUpstreamAccessUnavailableClientMessage, failoverErr.ClientMessage)
	require.False(t, failoverErr.RetryableOnSameAccount)
	require.Equal(t, "req_embeddings_access_state", failoverErr.ResponseHeaders.Get("x-request-id"))
	require.False(t, c.Writer.Written())
}

func TestForwardEmbeddings_NonAccessFailoverKeepsLegacyShape(t *testing.T) {
	gin.SetMode(gin.TestMode)

	reqBody := []byte(`{"model":"text-embedding-3-small","input":"hello"}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader(reqBody))

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limited"}}`)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID:       44,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key": "sk-test",
		},
	}

	result, err := svc.ForwardEmbeddings(context.Background(), c, account, reqBody, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
	require.Empty(t, failoverErr.Stage)
	require.Empty(t, failoverErr.Scope)
	require.Empty(t, failoverErr.Reason)
	require.Zero(t, failoverErr.ClientStatusCode)
	require.Empty(t, failoverErr.ClientMessage)
	require.Nil(t, failoverErr.ResponseHeaders)
	require.False(t, c.Writer.Written())
}

func forwardEmbeddingsValidationFixture(t *testing.T, requestBody, responseBody string, status int, cfg *config.Config) (*httptest.ResponseRecorder, *OpenAIForwardResult, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(requestBody))
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: status,
		Header: http.Header{
			"Content-Type":   []string{"application/json"},
			"X-Request-Id":   []string{"emb-validation"},
			"Retry-After":    []string{"17"},
			"X-Upstream-Key": []string{"must-not-leak"},
		},
		Body: io.NopCloser(strings.NewReader(responseBody)),
	}}
	if cfg == nil {
		cfg = &config.Config{}
	}
	svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
	account := &Account{
		ID: 45, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test"},
	}
	result, err := svc.ForwardEmbeddings(context.Background(), c, account, []byte(requestBody), "")
	return rec, result, err
}

func TestForwardEmbeddings_RejectsInvalidSuccessBeforeUsage(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{"empty body", ""},
		{"malformed JSON", `{"data":[`},
		{"nonobject JSON", `[{"embedding":[0.1]}]`},
		{"missing data", `{"usage":{"prompt_tokens":999}}`},
		{"empty data", `{"data":[],"usage":{"prompt_tokens":999}}`},
		{"null data", `{"data":null}`},
		{"nonarray data", `{"data":{"embedding":[0.1]}}`},
		{"missing embedding", `{"data":[{"index":0}]}`},
		{"empty vector", `{"data":[{"embedding":[]}]}`},
		{"null vector", `{"data":[{"embedding":null}]}`},
		{"string coordinate", `{"data":[{"embedding":[0.1,"0.2"]}]}`},
		{"null coordinate", `{"data":[{"embedding":[0.1,null]}]}`},
		{"nonfinite coordinate", `{"data":[{"embedding":[1e999]}]}`},
		{"invalid base64", `{"data":[{"embedding":"not base64!"}]}`},
		{"noncanonical base64", `{"data":[{"embedding":"AB=="}]}`},
		{"unpadded base64", `{"data":[{"embedding":"YQ"}]}`},
		{"empty base64", `{"data":[{"embedding":""}]}`},
		{"missing batch result", `{"data":[{"embedding":[0.1]}]}`},
		{"extra batch result", `{"data":[{"embedding":[0.1]},{"embedding":[0.2]},{"embedding":[0.3]}]}`},
		{"missing token batch result", `{"data":[{"embedding":[0.1]}]}`},
		{"missing contextual chunk", `{"data":[{"embedding":[0.1]},{"embedding":[0.2]}]}`},
		{"broken contextual chunk", `{"data":[{"embedding":[0.1]},{"embedding":[]},{"embedding":[0.3]}]}`},
		{"wrong contextual document counts", `{"data":[{"document_index":0,"embedding":[0.1]},{"document_index":0,"embedding":[0.2]},{"document_index":0,"embedding":[0.3]}]}`},
		{"negative index", `{"data":[{"index":-1,"embedding":[0.1]}]}`},
		{"out of range index", `{"data":[{"index":1,"embedding":[0.1]}]}`},
		{"fractional index", `{"data":[{"index":0.5,"embedding":[0.1]}]}`},
		{"string index", `{"data":[{"index":"0","embedding":[0.1]}]}`},
		{"duplicate batch index", `{"data":[{"index":0,"embedding":[0.1]},{"index":0,"embedding":[0.2]}]}`},
		{"duplicate contextual index", `{"data":[{"document_index":0,"index":0,"embedding":[0.1]},{"document_index":0,"index":0,"embedding":[0.2]},{"document_index":1,"index":0,"embedding":[0.3]}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := `{"model":"embed","input":"hello"}`
			switch test.name {
			case "missing batch result", "extra batch result", "duplicate batch index":
				request = `{"model":"embed","input":["hello","world"]}`
			case "missing token batch result":
				request = `{"model":"embed","input":[[1,2],[3]]}`
			case "missing contextual chunk", "broken contextual chunk", "wrong contextual document counts", "duplicate contextual index":
				request = `{"model":"embed","input":[["chunk1","chunk2"],["chunk3"]],"input_type":"document"}`
			}
			rec, result, err := forwardEmbeddingsValidationFixture(t, request, test.body, http.StatusOK, nil)
			require.Error(t, err, "invalid upstream output must not become a billable success")
			require.Nil(t, result)
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.True(t, gjson.Get(rec.Body.String(), "error.message").Exists())
			require.NotContains(t, rec.Body.String(), `"prompt_tokens":999`)
		})
	}
}

func TestForwardEmbeddings_HTTP200BusinessErrorPreservesStatusBodyAndRetryAfter(t *testing.T) {
	for _, test := range []struct {
		name   string
		body   string
		status int
	}{
		{"numeric error code", `{"error":{"code":429,"message":"rate limited"},"usage":{"prompt_tokens":999}}`, 429},
		{"integral decimal error code", `{"error":{"code":429.0,"message":"rate limited"}}`, 429},
		{"exponent error code", `{"error":{"code":4.29e2,"message":"rate limited"}}`, 429},
		{"string error code", `{"error":{"code":"422","message":"invalid dimensions"}}`, 422},
		{"nested status", `{"error":{"status":503,"code":"capacity","message":"try again"}}`, 503},
		{"nested status code", `{"error":{"status_code":400,"message":"invalid input"}}`, 400},
		{"top level status without code", `{"status":403,"message":"access denied"}`, 403},
		{"top level status", `{"code":"AIError","status":504,"message":"timed out"}`, 504},
		{"top level code", `{"code":409,"message":"conflict"}`, 409},
		{"unmapped business code", `{"code":"AIError","message":"AI服务异常"}`, 502},
		{"out of range code", `{"error":{"code":2001,"message":"upstream failure"}}`, 502},
		{"fractional code", `{"error":{"code":429.5,"message":"upstream failure"}}`, 502},
		{"untyped error", `{"error":{"message":"upstream failure"}}`, 502},
	} {
		t.Run(test.name, func(t *testing.T) {
			rec, result, err := forwardEmbeddingsValidationFixture(t, `{"model":"embed","input":"hello"}`, test.body, http.StatusOK, nil)
			require.Error(t, err)
			require.Nil(t, result, "business errors cannot return successful usage")
			require.Equal(t, test.status, rec.Code)
			require.Equal(t, test.body, rec.Body.String())
			require.Equal(t, "17", rec.Header().Get("Retry-After"))
			require.Equal(t, "emb-validation", rec.Header().Get("X-Request-Id"))
			require.Empty(t, rec.Header().Get("X-Upstream-Key"))
		})
	}
}

func TestForwardEmbeddings_ValidVectorsPreserveExactBody(t *testing.T) {
	for _, test := range []struct {
		name  string
		input string
		data  string
	}{
		{"numeric zero without index", `"hello"`, `[{"embedding":[0,0.2,-1]}]`},
		{"base64 without index", `"hello"`, `[{"embedding":"AACAPwAAAEA="}]`},
		{"batch optional indices", `["hello","world"]`, `[{"embedding":[0.1]},{"index":1,"embedding":[0.2]}]`},
		{"single token array", `[1,2,3]`, `[{"embedding":[0.1]}]`},
		{"token batch", `[[1,2],[3]]`, `[{"embedding":[0.1]},{"embedding":[0.2]}]`},
		{"contextual chunks", `[["chunk1","chunk2"],["chunk3"]]`, `[{"embedding":[0.1]},{"embedding":[0.2]},{"embedding":[0.3]}]`},
		{"contextual document indices", `[["chunk1","chunk2"],["chunk3"]]`, `[{"document_index":0,"index":0,"embedding":[0.1]},{"document_index":0,"index":1,"embedding":[0.2]},{"document_index":1,"index":0,"embedding":[0.3]}]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := "{\n \"code\":0,\"message\":\"Success\",\"data\":" + test.data + `,"usage":{"prompt_tokens":11,"total_tokens":11}}`
			rec, result, err := forwardEmbeddingsValidationFixture(t, `{"model":"embed","input":`+test.input+`}`, response, http.StatusOK, nil)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 11, result.Usage.InputTokens)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, response, rec.Body.String())
			require.Equal(t, "emb-validation", rec.Header().Get("X-Request-Id"))
			require.Empty(t, rec.Header().Get("X-Upstream-Key"))
		})
	}
}

func TestForwardEmbeddings_ConfiguredResponseLimitStillApplies(t *testing.T) {
	response := `{"data":[{"embedding":[0.1,0.2]}],"usage":{"prompt_tokens":11}}`
	for _, test := range []struct {
		name  string
		limit int64
	}{
		{"at limit", int64(len(response))},
		{"over limit", int64(len(response) - 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Gateway.UpstreamResponseReadMaxBytes = test.limit
			rec, result, err := forwardEmbeddingsValidationFixture(t, `{"model":"embed","input":"hello"}`, response, http.StatusOK, cfg)
			if test.limit == int64(len(response)) {
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, response, rec.Body.String())
				return
			}
			require.ErrorIs(t, err, ErrUpstreamResponseBodyTooLarge)
			require.Nil(t, result)
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.Contains(t, rec.Body.String(), "Upstream response too large")
		})
	}
}

func TestForwardEmbeddings_NonFailoverHTTPErrorPreservesResponse(t *testing.T) {
	body := `{"error":{"code":"invalid_input","message":"input rejected"}}`
	rec, result, err := forwardEmbeddingsValidationFixture(t, `{"model":"embed","input":"hello"}`, body, http.StatusUnprocessableEntity, nil)
	require.Error(t, err)
	require.Nil(t, result)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Equal(t, body, rec.Body.String())
	require.Equal(t, "17", rec.Header().Get("Retry-After"))
}
