package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

func (s *OpenAIGatewayService) ForwardEmbeddings(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	defaultMappedModel string,
) (*OpenAIForwardResult, error) {
	startTime := time.Now()

	originalModel := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	if originalModel == "" {
		writeOpenAIEmbeddingsError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return nil, fmt.Errorf("missing model in request")
	}

	billingModel := resolveOpenAIForwardModel(account, originalModel, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if err := requireOpenAIForwardModelEndpoint(c, account, upstreamModel, false, "/v1/embeddings"); err != nil {
		return nil, err
	}
	SetOpsUpstreamModel(c, upstreamModel)
	upstreamBody := body
	if upstreamModel != originalModel {
		upstreamBody = ReplaceModelInBody(body, upstreamModel)
	}

	logger.L().Debug("openai embeddings: forwarding",
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("billing_model", billingModel),
		zap.String("upstream_model", upstreamModel),
	)

	apiKey := strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if apiKey == "" {
		return nil, fmt.Errorf("account %d missing api_key", account.ID)
	}
	// 协议感知：Anthropic 协议账号的凭证 base_url 指向 /anthropic 端点，
	// embeddings 需使用 OpenAI 格式 base。
	baseURL := account.GetOpenAIFormatBaseURL()
	if baseURL == "" {
		if account.IsMultiProtocolAPIKey() {
			return nil, fmt.Errorf("account %d has no openai embeddings base url", account.ID)
		}
		baseURL = "https://api.openai.com"
	}
	validatedURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid base_url: %w", err)
	}
	targetURL := buildOpenAIEmbeddingsURL(validatedURL)

	upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
	upstreamReq, err := http.NewRequestWithContext(upstreamCtx, http.MethodPost, targetURL, bytes.NewReader(upstreamBody))
	releaseUpstreamCtx()
	if err != nil {
		return nil, fmt.Errorf("build upstream request: %w", err)
	}
	upstreamReq = upstreamReq.WithContext(WithHTTPUpstreamProfile(upstreamReq.Context(), HTTPUpstreamProfileOpenAI))
	upstreamReq.Header.Set("Content-Type", "application/json")
	upstreamReq.Header.Set("Authorization", "Bearer "+apiKey)
	upstreamReq.Header.Set("Accept", "application/json")
	for key, values := range c.Request.Header {
		lowerKey := strings.ToLower(key)
		if openaiCCRawAllowedHeaders[lowerKey] {
			for _, v := range values {
				upstreamReq.Header.Add(key, v)
			}
		}
	}
	if customUA := account.GetOpenAIUserAgent(); customUA != "" {
		upstreamReq.Header.Set("user-agent", customUA)
	}

	// 账号级请求头覆写（仅 openai api_key 账号启用时生效）
	account.ApplyHeaderOverrides(upstreamReq.Context(), upstreamReq.Header)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	resp, err := s.doOpenAIUpstream(upstreamReq, proxyURL, account)
	if err != nil {
		safeErr := sanitizeUpstreamErrorMessage(err.Error())
		setOpsUpstreamError(c, 0, safeErr, "")
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: 0,
			Kind:               "request_error",
			Message:            safeErr,
		})
		writeOpenAIEmbeddingsError(c, http.StatusBadGateway, "upstream_error", "Upstream request failed")
		return nil, fmt.Errorf("upstream request failed: %s", safeErr)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		respBody := s.readUpstreamErrorBody(resp)
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(respBody))

		upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
		upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
		if s.shouldFailoverOpenAIUpstreamResponse(account, resp.StatusCode, upstreamMsg, respBody) {
			upstreamDetail := ""
			if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
				maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
				if maxBytes <= 0 {
					maxBytes = 2048
				}
				upstreamDetail = truncateString(string(respBody), maxBytes)
			}
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  resp.Header.Get("x-request-id"),
				Kind:               "failover",
				Message:            upstreamMsg,
				Detail:             upstreamDetail,
			})
			shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody, upstreamModel)
			retryableOnSameAccount := !shouldDisable && account.IsPoolMode() && account.IsPoolModeRetryableStatus(resp.StatusCode)
			if account.IsOpenAIOAuth() && resp.StatusCode == http.StatusTooManyRequests {
				return nil, s.newOpenAIAccountFailoverError(account, resp.StatusCode, resp.Header, respBody, upstreamMsg, shouldDisable, retryableOnSameAccount)
			}
			if isOpenAIHTTPUpstreamAccessStateError(resp.StatusCode, upstreamMsg, respBody) {
				return nil, newOpenAIUpstreamFailoverError(resp.StatusCode, resp.Header, respBody, upstreamMsg, retryableOnSameAccount)
			}
			return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseBody: respBody, RetryableOnSameAccount: retryableOnSameAccount}
		}
		writeOpenAIEmbeddingsUpstreamResponse(c, resp, respBody, s.responseHeaderFilter)
		return nil, fmt.Errorf("upstream returned status %d", resp.StatusCode)
	}

	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		if !errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
			writeOpenAIEmbeddingsError(c, http.StatusBadGateway, "api_error", "Failed to read upstream response")
		}
		return nil, fmt.Errorf("read upstream body: %w", err)
	}

	if status, failed := openAIEmbeddingsBusinessErrorStatus(respBody); failed {
		message := firstNonEmptyString(extractOpenAISSEErrorMessage(respBody), "Upstream embeddings request failed")
		recordOpenAIEmbeddingsResponseError(c, account, resp, status, message)
		errorResponse := *resp
		errorResponse.StatusCode = status
		writeOpenAIEmbeddingsUpstreamResponse(c, &errorResponse, respBody, s.responseHeaderFilter)
		return nil, fmt.Errorf("upstream embeddings request failed: %s", message)
	}
	if err := validateOpenAIEmbeddingsResponse(body, respBody); err != nil {
		recordOpenAIEmbeddingsResponseError(c, account, resp, http.StatusBadGateway, err.Error())
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		writeOpenAIEmbeddingsError(c, http.StatusBadGateway, "upstream_error", err.Error())
		return nil, err
	}

	writeOpenAIEmbeddingsUpstreamResponse(c, resp, respBody, s.responseHeaderFilter)

	return &OpenAIForwardResult{
		RequestID:       firstNonEmptyString(resp.Header.Get("x-request-id"), resp.Header.Get("request-id")),
		UpstreamHeaders: resp.Header,
		Usage:           extractOpenAIEmbeddingsUsage(respBody),
		Model:           originalModel,
		BillingModel:    billingModel,
		UpstreamModel:   upstreamModel,
		Stream:          false,
		Duration:        time.Since(startTime),
	}, nil
}

// Reuse the compatible-protocol business-error detector, while retaining every
// explicit HTTP error status instead of applying chat-specific semantic guesses.
func openAIEmbeddingsBusinessErrorStatus(body []byte) (int, bool) {
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return 0, false
	}
	businessError := isCCUpstreamErrorPayload(body)
	message := strings.TrimSpace(gjson.GetBytes(body, "message").String())
	for _, path := range []string{"error.status_code", "error.status", "status_code", "status", "error.code", "code"} {
		value := gjson.GetBytes(body, path)
		if value.Type != gjson.Number && value.Type != gjson.String {
			continue
		}
		status, err := strconv.Atoi(strings.TrimSpace(value.String()))
		if err == nil && status >= 400 && status <= 599 && (businessError || message != "") {
			return status, true
		}
	}
	if businessError {
		return http.StatusBadGateway, true
	}
	return 0, false
}

func validateOpenAIEmbeddingsResponse(requestBody, responseBody []byte) error {
	if !gjson.ValidBytes(responseBody) || !gjson.ParseBytes(responseBody).IsObject() {
		return errors.New("invalid JSON in upstream embeddings response")
	}
	data := gjson.GetBytes(responseBody, "data")
	if !data.IsArray() || len(data.Array()) == 0 {
		return errors.New("upstream embeddings response has no embeddings")
	}
	items := data.Array()
	count, documentCounts, known := openAIEmbeddingsInputCounts(gjson.GetBytes(requestBody, "input"))
	if known && len(items) != count {
		return fmt.Errorf("upstream embeddings response count does not match input: got %d, want %d", len(items), count)
	}

	seenDocuments := make([]int, len(documentCounts))
	seenIndices := make(map[string]bool)
	allDocumentIndices := len(documentCounts) > 0
	for _, item := range items {
		if !item.IsObject() {
			return errors.New("invalid item in upstream embeddings response")
		}
		vector := item.Get("embedding")
		switch {
		case vector.IsArray():
			coordinates := vector.Array()
			if len(coordinates) == 0 {
				return errors.New("upstream embeddings response has an empty vector")
			}
			for _, coordinate := range coordinates {
				if coordinate.Type != gjson.Number || math.IsNaN(coordinate.Float()) || math.IsInf(coordinate.Float(), 0) {
					return errors.New("upstream embeddings response has an invalid vector coordinate")
				}
			}
		case vector.Type == gjson.String:
			decoded, err := base64.StdEncoding.Strict().DecodeString(vector.String())
			if err != nil || len(decoded) == 0 || base64.StdEncoding.EncodeToString(decoded) != vector.String() {
				return errors.New("upstream embeddings response has an invalid base64 vector")
			}
		default:
			return errors.New("upstream embeddings response has an invalid vector")
		}
		documentKey := ""
		if len(documentCounts) > 0 {
			documentIndex := item.Get("document_index")
			if !documentIndex.Exists() {
				allDocumentIndices = false
			} else {
				if documentIndex.Type != gjson.Number || documentIndex.Float() != float64(documentIndex.Int()) || documentIndex.Int() < 0 || documentIndex.Int() >= int64(len(documentCounts)) {
					return errors.New("upstream embeddings response has an invalid document index")
				}
				seenDocuments[documentIndex.Int()]++
				documentKey = strconv.FormatInt(documentIndex.Int(), 10)
			}
		}
		if index := item.Get("index"); index.Exists() {
			if index.Type != gjson.Number || index.Float() != float64(index.Int()) || index.Int() < 0 || index.Int() >= int64(len(items)) {
				return errors.New("upstream embeddings response has an invalid index")
			}
			key := documentKey + ":" + strconv.FormatInt(index.Int(), 10)
			if seenIndices[key] {
				return errors.New("upstream embeddings response has duplicate indices")
			}
			seenIndices[key] = true
		}
	}
	if allDocumentIndices {
		for index, expected := range documentCounts {
			if seenDocuments[index] != expected {
				return errors.New("upstream embeddings response count does not match document chunks")
			}
		}
	}
	return nil
}

// Unknown multimodal shapes retain upstream compatibility. Standard text/token
// inputs and contextual text documents have deterministic result cardinality.
func openAIEmbeddingsInputCounts(input gjson.Result) (int, []int, bool) {
	if input.Type == gjson.String {
		return 1, nil, true
	}
	if !input.IsArray() {
		return 0, nil, false
	}
	items := input.Array()
	if len(items) == 0 {
		return 0, nil, true
	}
	firstType := items[0].Type
	if firstType == gjson.String || firstType == gjson.Number {
		for _, item := range items {
			if item.Type != firstType {
				return 0, nil, false
			}
		}
		if firstType == gjson.Number {
			return 1, nil, true
		}
		return len(items), nil, true
	}
	allStrings, allNumbers := true, true
	documentCounts := make([]int, len(items))
	totalChunks := 0
	for index, item := range items {
		if !item.IsArray() {
			return 0, nil, false
		}
		chunks := item.Array()
		documentCounts[index] = len(chunks)
		totalChunks += len(chunks)
		for _, chunk := range chunks {
			allStrings = allStrings && chunk.Type == gjson.String
			allNumbers = allNumbers && chunk.Type == gjson.Number
		}
	}
	if allStrings {
		return totalChunks, documentCounts, true
	}
	if allNumbers {
		return len(items), nil, true
	}
	return 0, nil, false
}

func recordOpenAIEmbeddingsResponseError(c *gin.Context, account *Account, resp *http.Response, status int, message string) {
	setOpsUpstreamError(c, status, message, "")
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: status,
		UpstreamRequestID:  resp.Header.Get("x-request-id"),
		Kind:               "invalid_response",
		Message:            message,
	})
}

func writeOpenAIEmbeddingsUpstreamResponse(c *gin.Context, resp *http.Response, body []byte, filter *responseheaders.CompiledHeaderFilter) {
	if c == nil || resp == nil {
		return
	}
	if c.Writer.Written() {
		return
	}
	if resp.Header != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, filter)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		c.Writer.Header().Set("Content-Type", ct)
	} else {
		c.Writer.Header().Set("Content-Type", "application/json")
	}
	c.Writer.WriteHeader(resp.StatusCode)
	_, _ = c.Writer.Write(body)
}

func writeOpenAIEmbeddingsError(c *gin.Context, statusCode int, errType, message string) {
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
}

func extractOpenAIEmbeddingsUsage(body []byte) OpenAIUsage {
	usage := gjson.GetBytes(body, "usage")
	if !usage.Exists() || !usage.IsObject() {
		return OpenAIUsage{}
	}
	inputTokens := firstPositiveGJSONInt(
		usage.Get("prompt_tokens"),
		usage.Get("input_tokens"),
		usage.Get("total_tokens"),
	)
	outputTokens := firstPositiveGJSONInt(
		usage.Get("completion_tokens"),
		usage.Get("output_tokens"),
	)
	cacheReadTokens := openAICacheReadTokensFromUsage(usage)
	cacheCreationTokens := openAICacheCreationTokensFromUsage(usage)
	// 多模态 embedding（如 doubao-embedding-vision）回传图文 token 拆分，
	// 用于图文不同价计费；纯文本 embedding 该字段为 0，行为不变。
	imageInputTokens := firstPositiveGJSONInt(
		usage.Get("prompt_tokens_details.image_tokens"),
		usage.Get("input_tokens_details.image_tokens"),
	)
	return OpenAIUsage{
		InputTokens:              inputTokens,
		ImageInputTokens:         imageInputTokens,
		OutputTokens:             outputTokens,
		CacheReadInputTokens:     cacheReadTokens,
		CacheCreationInputTokens: cacheCreationTokens,
	}
}

func firstPositiveGJSONInt(values ...gjson.Result) int {
	for _, value := range values {
		if !value.Exists() {
			continue
		}
		n := int(value.Int())
		if n > 0 {
			return n
		}
	}
	return 0
}

func buildOpenAIEmbeddingsURL(base string) string {
	return buildOpenAIEndpointURL(base, "/v1/embeddings")
}
