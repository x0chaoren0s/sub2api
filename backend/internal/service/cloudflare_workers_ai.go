package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	_ "golang.org/x/image/webp"
)

var cloudflareAccountPath = regexp.MustCompile(`^/client/v4/accounts/[a-fA-F0-9]{32}/ai$`)
var cloudflareModelName = regexp.MustCompile(`^@(cf|hf)/[a-zA-Z0-9_-]+/[a-zA-Z0-9_.-]+$`)

// A provider marker keeps incomplete configuration on its own error path.
// Official Workers AI URLs also work for accounts created before the marker.
func isCloudflareWorkersAIAccount(account *Account) bool {
	if account == nil || account.Platform != PlatformOpenAI || account.Type != AccountTypeAPIKey {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(account.GetCredential("media_provider")), "cloudflare") {
		return true
	}
	_, err := cloudflareWorkersAIBaseURL(account)
	return err == nil
}

// This identifies a namespace, not a capability. The account catalog and the
// Cloudflare-only scheduler fence determine whether the model can generate images.
func isCloudflareImageModel(model string) bool {
	return strings.HasPrefix(strings.TrimSpace(model), "@cf/") ||
		strings.HasPrefix(strings.TrimSpace(model), "@hf/")
}

func cloudflareWorkersAIBaseURL(account *Account) (string, error) {
	if account == nil {
		return "", fmt.Errorf("Cloudflare account is required")
	}
	raw := strings.TrimSpace(account.GetCredential("base_url"))
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Scheme != "https" || u.Host != "api.cloudflare.com" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return "", fmt.Errorf("Cloudflare base_url must be https://api.cloudflare.com/client/v4/accounts/{account_id}/ai")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !cloudflareAccountPath.MatchString(u.Path) {
		return "", fmt.Errorf("Cloudflare base_url requires a 32 character account ID and the /ai path")
	}
	return u.String(), nil
}

type cloudflareCatalogModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Deprecated  bool   `json:"deprecated"`
	Task        struct {
		Name string `json:"name"`
	} `json:"task"`
}

// The native catalog is paginated, unlike OpenAI's /models. Never return a
// partial result after a failed page. A valid empty catalog remains authoritative.
func (s *AccountTestService) fetchCloudflareWorkersAIModelCatalog(ctx context.Context, account *Account) ([]string, []byte, error) {
	baseURL, err := cloudflareWorkersAIBaseURL(account)
	if err != nil {
		return nil, nil, newUpstreamModelSyncConfigError(err.Error(), err)
	}
	token := strings.TrimSpace(account.GetCredential("api_key"))
	if token == "" {
		return nil, nil, newUpstreamModelSyncConfigError("Cloudflare API token is required in api_key", nil)
	}
	if s == nil || s.httpUpstream == nil {
		return nil, nil, newUpstreamModelSyncConfigError("Upstream HTTP client is not configured", nil)
	}
	if _, err := s.validateUpstreamBaseURL(baseURL); err != nil {
		return nil, nil, newUpstreamModelSyncConfigError("Cloudflare base URL is not allowed", err)
	}
	ids := make([]string, 0)
	entries := make([]map[string]any, 0)
	seen := make(map[string]bool)
	const perPage = 100
	for page := 1; ; page++ {
		if page > 1000 {
			return nil, nil, newUpstreamModelSyncUpstreamError("Cloudflare model catalog exceeded the pagination limit", nil)
		}
		listURL := fmt.Sprintf("%s/models/search?page=%d&per_page=%d&include_deprecated=false", baseURL, page, perPage)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
		if err != nil {
			return nil, nil, newUpstreamModelSyncConfigError("Invalid Cloudflare model catalog URL", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		body, err := s.readUpstreamModelsResponse(req, account)
		if err != nil {
			return nil, nil, err
		}
		if status, message, failed := cloudflareBusinessError(body); failed {
			return nil, nil, &UpstreamModelSyncError{Kind: UpstreamModelSyncErrorUpstream, Message: message, StatusCode: status}
		}
		var response struct {
			Success *bool                    `json:"success"`
			Result  []cloudflareCatalogModel `json:"result"`
			Errors  []json.RawMessage        `json:"errors"`
			Info    struct {
				Page       int `json:"page"`
				TotalPages int `json:"total_pages"`
				TotalCount int `json:"total_count"`
				PerPage    int `json:"per_page"`
			} `json:"result_info"`
		}
		if err := json.Unmarshal(body, &response); err != nil || response.Success == nil ||
			!*response.Success || len(response.Errors) > 0 || response.Result == nil {
			return nil, nil, newUpstreamModelSyncUpstreamError("Cloudflare model catalog returned an invalid or unsuccessful response", err)
		}
		if response.Info.Page != 0 && response.Info.Page != page {
			return nil, nil, newUpstreamModelSyncUpstreamError("Cloudflare model catalog returned an unexpected page", nil)
		}
		added := 0
		for _, model := range response.Result {
			name := strings.TrimSpace(model.Name)
			if name == "" || model.Deprecated || seen[name] {
				continue
			}
			seen[name] = true
			ids = append(ids, name)
			entries = append(entries, cloudflareCatalogEntry(model))
			added++
		}
		if response.Info.TotalPages > 0 {
			if page >= response.Info.TotalPages {
				break
			}
		} else {
			pageSize := response.Info.PerPage
			if pageSize <= 0 {
				pageSize = perPage
			}
			if (response.Info.TotalCount > 0 && page*pageSize >= response.Info.TotalCount) ||
				(response.Info.TotalCount == 0 && len(response.Result) < pageSize) {
				break
			}
		}
		if len(response.Result) == 0 || added == 0 {
			return nil, nil, newUpstreamModelSyncUpstreamError("Cloudflare model catalog pagination made no progress", nil)
		}
	}
	body, err := json.Marshal(map[string]any{"object": "list", "data": entries})
	if err != nil {
		return nil, nil, err
	}
	return ids, body, nil
}

func cloudflareBusinessError(body []byte) (int, string, bool) {
	var envelope struct {
		Success *bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &envelope) != nil ||
		((envelope.Success == nil || *envelope.Success) && len(envelope.Errors) == 0) {
		return 0, "", false
	}
	status := http.StatusBadGateway
	messages := make([]string, 0, len(envelope.Errors))
	for _, upstreamError := range envelope.Errors {
		if upstreamError.Code >= 400 && upstreamError.Code <= 599 {
			status = upstreamError.Code
		}
		if message := strings.TrimSpace(upstreamError.Message); message != "" {
			messages = append(messages, message)
		}
	}
	message := firstNonEmptyString(strings.Join(messages, "; "), "Cloudflare returned an unsuccessful response")
	return status, sanitizeUpstreamErrorMessage(message), true
}

func cloudflareCatalogEntry(model cloudflareCatalogModel) map[string]any {
	entry := map[string]any{
		"id": strings.TrimSpace(model.Name), "object": "model", "owned_by": "cloudflare",
		"description": model.Description, "pricing_labels": []string{"free_quota"},
		"classification_source": "cloudflare_workers_ai_task",
		"supported_endpoints":   []string{}, "declared_endpoints": []string{},
	}
	var inputs, outputs, kinds, declared []string
	switch strings.ToLower(strings.TrimSpace(model.Task.Name)) {
	case "text-to-image":
		inputs, outputs, kinds = []string{"text"}, []string{"image"}, []string{"images"}
		declared = []string{openAIImagesGenerationsEndpoint}
		entry["supported_endpoints"] = declared
	case "text generation":
		inputs, outputs, kinds = []string{"text"}, []string{"text"}, []string{"chat"}
		declared = []string{"/v1/chat/completions"}
	case "text embeddings":
		inputs, outputs, kinds = []string{"text"}, []string{"embeddings"}, []string{"embeddings"}
		declared = []string{"/v1/embeddings"}
	case "text-to-speech":
		inputs, outputs, kinds = []string{"text"}, []string{"speech"}, []string{"tts"}
		declared = []string{"/v1/audio/speech"}
	case "automatic speech recognition":
		inputs, outputs, kinds = []string{"audio"}, []string{"transcription"}, []string{"stt"}
		declared = []string{"/v1/audio/transcriptions"}
	case "image-to-image":
		inputs, outputs, kinds = []string{"image", "text"}, []string{"image"}, []string{"images"}
		declared = []string{openAIImagesEditsEndpoint}
	}
	if len(inputs) > 0 {
		entry["input_modalities"], entry["output_modalities"] = inputs, outputs
	}
	if len(kinds) > 0 {
		entry["service_kinds"] = kinds
	}
	if len(declared) > 0 {
		entry["declared_endpoints"] = declared
	}
	return entry
}

// Only options verified against the model's native schema are forwarded.
// https://developers.cloudflare.com/workers-ai/models/flux-1-schnell/
// https://developers.cloudflare.com/workers-ai/models/stable-diffusion-xl-base-1.0/schema-input.json
func cloudflareImagesRunBody(parsed *OpenAIImagesRequest, model string) ([]byte, error) {
	if parsed == nil || parsed.IsEdits() || parsed.Multipart {
		return nil, fmt.Errorf("Cloudflare supports JSON images/generations only; image edits are not supported")
	}
	if parsed.Stream || parsed.N != 1 {
		return nil, fmt.Errorf("Cloudflare image generation requires stream=false and n=1")
	}
	if parsed.ResponseFormat != "" && parsed.ResponseFormat != "b64_json" {
		return nil, fmt.Errorf("Cloudflare image generation supports response_format=b64_json only")
	}
	if !cloudflareModelName.MatchString(model) {
		return nil, fmt.Errorf("Cloudflare requires a native @cf/author/model or @hf/author/model ID")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(parsed.Body, &raw); err != nil || raw == nil {
		return nil, fmt.Errorf("Cloudflare image request must be a JSON object")
	}
	var prompt string
	if err := json.Unmarshal(raw["prompt"], &prompt); err != nil || strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("Cloudflare image generation requires a nonempty prompt")
	}
	run := map[string]any{"prompt": prompt}
	sdxl := model == "@cf/stabilityai/stable-diffusion-xl-base-1.0"
	flux := model == "@cf/black-forest-labs/flux-1-schnell"
	for name, value := range raw {
		switch name {
		case "model", "prompt", "response_format":
			continue
		case "n":
			var n int
			if err := json.Unmarshal(value, &n); err != nil || n != 1 {
				return nil, fmt.Errorf("Cloudflare image generation requires n=1")
			}
		case "stream":
			var stream bool
			if err := json.Unmarshal(value, &stream); err != nil || stream {
				return nil, fmt.Errorf("Cloudflare image generation does not support streaming")
			}
		case "size":
			var size string
			if err := json.Unmarshal(value, &size); err != nil || !sdxl {
				return nil, fmt.Errorf("Cloudflare size is supported only for the stable-diffusion-xl-base-1.0 adapter")
			}
			parts := strings.Split(size, "x")
			if len(parts) != 2 {
				return nil, fmt.Errorf("Cloudflare size must be WIDTHxHEIGHT")
			}
			width, errW := strconv.Atoi(parts[0])
			height, errH := strconv.Atoi(parts[1])
			if errW != nil || errH != nil || width < 256 || width > 2048 || height < 256 || height > 2048 {
				return nil, fmt.Errorf("Cloudflare width and height must be integers between 256 and 2048")
			}
			run["width"], run["height"] = width, height
		case "seed", "num_steps", "steps":
			if (!sdxl && !flux) || (name == "steps" && !flux) || (name == "num_steps" && !sdxl) {
				return nil, fmt.Errorf("Cloudflare model does not support parameter %q", name)
			}
			var number int64
			if err := json.Unmarshal(value, &number); err != nil ||
				(name == "seed" && number < 0) ||
				(name == "steps" && (number < 1 || number > 8)) ||
				(name == "num_steps" && (number < 1 || number > 20)) {
				return nil, fmt.Errorf("invalid Cloudflare parameter %q", name)
			}
			run[name] = number
		case "negative_prompt":
			var text string
			if !sdxl || json.Unmarshal(value, &text) != nil {
				return nil, fmt.Errorf("Cloudflare model does not support parameter %q", name)
			}
			run[name] = text
		case "guidance":
			var number float64
			if !sdxl || json.Unmarshal(value, &number) != nil || number < 0 {
				return nil, fmt.Errorf("invalid Cloudflare parameter %q", name)
			}
			run[name] = number
		default:
			return nil, fmt.Errorf("Cloudflare image generation does not support parameter %q", name)
		}
	}
	return json.Marshal(run)
}

func cloudflareImageResponse(body []byte, contentType string) ([]byte, error) {
	imageBytes := body
	if !strings.HasPrefix(strings.ToLower(contentType), "image/") {
		var response struct {
			Success *bool             `json:"success"`
			Errors  []json.RawMessage `json:"errors"`
			Result  struct {
				Image string `json:"image"`
			} `json:"result"`
		}
		if err := json.Unmarshal(body, &response); err != nil || (response.Success != nil && !*response.Success) || len(response.Errors) > 0 {
			return nil, fmt.Errorf("Cloudflare image generation returned an unsuccessful response")
		}
		var err error
		imageBytes, err = base64.StdEncoding.DecodeString(response.Result.Image)
		if err != nil {
			return nil, fmt.Errorf("Cloudflare image generation returned invalid base64")
		}
	}
	if len(imageBytes) == 0 {
		return nil, fmt.Errorf("Cloudflare image generation returned no image")
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(imageBytes))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return nil, fmt.Errorf("Cloudflare image generation returned invalid image data")
	}
	// A valid header alone does not establish a complete generated image.
	if int64(config.Width)*int64(config.Height) > 4096*4096 {
		return nil, fmt.Errorf("Cloudflare image dimensions exceed the supported limit")
	}
	if _, _, err := image.Decode(bytes.NewReader(imageBytes)); err != nil {
		return nil, fmt.Errorf("Cloudflare image generation returned incomplete image data")
	}
	return json.Marshal(map[string]any{
		"created": time.Now().Unix(),
		"data": []map[string]any{{"b64_json": base64.StdEncoding.EncodeToString(imageBytes),
			"size": fmt.Sprintf("%dx%d", config.Width, config.Height)}},
	})
}

func (s *OpenAIGatewayService) forwardCloudflareImages(ctx context.Context, c *gin.Context, account *Account, parsed *OpenAIImagesRequest, requestModel, upstreamModel string) (*OpenAIForwardResult, error) {
	start := time.Now()
	fail := func(status int, message string, headers http.Header) (*OpenAIForwardResult, error) {
		message = sanitizeUpstreamErrorMessage(message)
		setOpsUpstreamError(c, status, message, "")
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID: opsUpstreamProxyID(account), ProxyName: opsUpstreamProxyName(account),
			Platform: account.Platform, AccountID: account.ID, AccountName: account.Name,
			UpstreamStatusCode: status, Kind: "cloudflare_images_error", Message: message,
		})
		if retryAfter := headers.Get("Retry-After"); retryAfter != "" {
			c.Header("Retry-After", retryAfter)
		}
		upErr := &OpenAIImagesUpstreamError{StatusCode: status, ErrorType: "upstream_error", Message: message}
		if status == http.StatusBadRequest {
			upErr.ErrorType = "invalid_request_error"
		}
		writeOpenAIImagesUpstreamErrorResponse(c, upErr)
		return nil, upErr
	}
	runBody, err := cloudflareImagesRunBody(parsed, upstreamModel)
	if err != nil {
		return fail(http.StatusBadRequest, err.Error(), nil)
	}
	baseURL, err := cloudflareWorkersAIBaseURL(account)
	if err != nil {
		return fail(http.StatusBadGateway, err.Error(), nil)
	}
	if _, err := s.validateUpstreamBaseURL(baseURL); err != nil {
		return fail(http.StatusBadGateway, "Cloudflare base URL is not allowed", nil)
	}
	token := strings.TrimSpace(account.GetCredential("api_key"))
	if token == "" {
		return fail(http.StatusBadGateway, "Cloudflare API token is required in api_key", nil)
	}
	if s.httpUpstream == nil {
		return fail(http.StatusBadGateway, "Upstream HTTP client is not configured", nil)
	}
	upstreamCtx, release := detachUpstreamContext(ctx, s.openAIImageDrainTimeout())
	defer release()
	req, err := http.NewRequestWithContext(upstreamCtx, http.MethodPost, baseURL+"/run/"+upstreamModel, bytes.NewReader(runBody))
	if err != nil {
		return fail(http.StatusBadGateway, "Invalid Cloudflare run URL", nil)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	proxyURL := upstreamModelsProxyURL(account)
	SetOpsUpstreamModel(c, upstreamModel)
	upstreamStart := time.Now()
	resp, err := s.doOpenAIUpstream(req, proxyURL, account)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
	if err != nil {
		return fail(http.StatusBadGateway, "Cloudflare image request failed: "+err.Error(), nil)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, openAIImageMaxDownloadBytes+1))
	if err != nil || len(body) > openAIImageMaxDownloadBytes {
		return fail(http.StatusBadGateway, "Cloudflare image response could not be read within the size limit", resp.Header)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status := resp.StatusCode
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		_, message, _ := cloudflareBusinessError(body)
		return fail(status, firstNonEmptyString(message, fmt.Sprintf("Cloudflare image generation failed with HTTP %d", resp.StatusCode)), resp.Header)
	}
	if status, message, failed := cloudflareBusinessError(body); failed {
		return fail(status, message, resp.Header)
	}
	converted, err := cloudflareImageResponse(body, resp.Header.Get("Content-Type"))
	if err != nil {
		return fail(http.StatusBadGateway, err.Error(), resp.Header)
	}
	resp.Body = io.NopCloser(bytes.NewReader(converted))
	resp.Header.Set("Content-Type", "application/json")
	resp.Header.Del("Content-Length")
	usage, count, sizes, err := s.handleOpenAIImagesNonStreamingResponse(upstreamCtx, resp, c, account, parsed)
	if err != nil {
		return nil, err
	}
	return &OpenAIForwardResult{
		RequestID: resp.Header.Get("cf-ray"), UpstreamHeaders: resp.Header,
		Usage: usage, Model: requestModel, UpstreamModel: upstreamModel,
		ResponseHeaders: resp.Header.Clone(), Duration: time.Since(start),
		ImageEndpoint: true, ImageCount: count, ImageSize: parsed.SizeTier,
		ImageInputSize: parsed.Size, ImageOutputSizes: sizes,
	}, nil
}
