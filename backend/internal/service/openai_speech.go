package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// ValidateOpenAISpeechRequest runs before billing admission and upstream calls.
func ValidateOpenAISpeechRequest(body []byte) error {
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return fmt.Errorf("speech request must be a JSON object")
	}
	for _, field := range []string{"model", "input"} {
		value := gjson.GetBytes(body, field)
		if value.Type != gjson.String || strings.TrimSpace(value.String()) == "" {
			return fmt.Errorf("%s must be a nonempty string", field)
		}
	}
	if stream := gjson.GetBytes(body, "stream"); stream.Exists() && stream.Type != gjson.False {
		return fmt.Errorf("streaming speech is not supported")
	}
	return nil
}

func (s *OpenAIGatewayService) ForwardSpeech(ctx context.Context, c *gin.Context, account *Account, body []byte, defaultMappedModel string) (*OpenAIForwardResult, error) {
	started := time.Now()
	if err := ValidateOpenAISpeechRequest(body); err != nil {
		writeOpenAIEmbeddingsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	original := gjson.GetBytes(body, "model").String()
	billingModel := resolveOpenAIForwardModel(account, original, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySpeech) {
		err := fmt.Errorf("account does not support the speech endpoint")
		writeOpenAIEmbeddingsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	if err := requireOpenAIForwardModelEndpoint(c, account, upstreamModel, false, "/v1/audio/speech"); err != nil {
		return nil, err
	}
	SetOpsUpstreamModel(c, upstreamModel)
	SetActualOpenAIUpstreamEndpoint(c, "/v1/audio/speech")
	upstreamBody := body
	if upstreamModel != original {
		upstreamBody = ReplaceModelInBody(body, upstreamModel)
	}
	if isFreeTTSAccount(account) {
		result, err := s.forwardFreeTTSAudio(ctx, c, account, upstreamBody, upstreamModel)
		if result != nil {
			result.Model, result.BillingModel, result.UpstreamModel = original, billingModel, upstreamModel
		}
		return result, err
	}
	key := strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if key == "" {
		return nil, fmt.Errorf("speech account %d is missing api_key", account.ID)
	}
	base := firstNonEmptyString(account.GetOpenAIFormatBaseURL(), "https://api.openai.com")
	validated, err := s.validateUpstreamBaseURL(base)
	if err != nil {
		return nil, fmt.Errorf("invalid speech base_url: %w", err)
	}
	upstreamCtx, release := detachUpstreamContext(ctx)
	defer release()
	req, err := http.NewRequestWithContext(upstreamCtx, http.MethodPost, buildOpenAIEndpointURL(validated, "/v1/audio/speech"), bytes.NewReader(upstreamBody))
	if err != nil {
		return nil, err
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "audio/*, application/json")
	if ua := account.GetOpenAIUserAgent(); ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	proxy := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxy = account.Proxy.URL()
	}
	response, err := s.doOpenAIUpstream(req, proxy, account)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(started).Milliseconds())
	if err != nil {
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
	}
	defer func() { _ = response.Body.Close() }()
	audio, err := ReadUpstreamResponseBody(response.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return nil, err
	}
	responseheaders.WriteFilteredHeaders(c.Writer.Header(), response.Header, s.responseHeaderFilter)
	// Retry-After must survive even when the optional header filter is absent.
	if retry := response.Header.Get("Retry-After"); retry != "" {
		c.Header("Retry-After", retry)
	}
	status, businessError := openAIEmbeddingsBusinessErrorStatus(audio)
	if response.StatusCode < 200 || response.StatusCode >= 300 || businessError {
		if response.StatusCode >= 400 && response.StatusCode <= 599 {
			status = response.StatusCode
		}
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		message := sanitizeUpstreamErrorMessage(firstNonEmptyString(extractUpstreamErrorMessage(audio), extractOpenAISSEErrorMessage(audio), "Upstream speech request failed"))
		recordOpenAIEmbeddingsResponseError(c, account, response, status, message)
		s.handleOpenAIAccountUpstreamError(ctx, account, status, response.Header, audio, upstreamModel)
		writeOpenAIEmbeddingsError(c, status, "upstream_error", message)
		return nil, fmt.Errorf("speech upstream returned %d: %s", status, message)
	}
	format := firstNonEmptyString(gjson.GetBytes(body, "response_format").String(), "mp3")
	if err := validateSpeechAudio(audio, response.Header.Get("Content-Type"), format); err != nil {
		recordOpenAIEmbeddingsResponseError(c, account, response, http.StatusBadGateway, err.Error())
		writeOpenAIEmbeddingsError(c, http.StatusBadGateway, "upstream_error", err.Error())
		return nil, err
	}
	c.Data(http.StatusOK, response.Header.Get("Content-Type"), audio)
	return &OpenAIForwardResult{
		RequestID:       firstNonEmptyString(response.Header.Get("x-request-id"), response.Header.Get("request-id")),
		UpstreamHeaders: response.Header, Model: original, BillingModel: billingModel, UpstreamModel: upstreamModel,
		Duration: time.Since(started), UpstreamEndpoint: "/v1/audio/speech",
		AudioUsage: &AudioUsage{Mode: "tts", DurationOrUnits: float64(utf8.RuneCountInString(gjson.GetBytes(body, "input").String())) / 1e6},
	}, nil
}

// Validate container signatures before committing an audio success response.
// In particular, an upstream JSON/HTML error labelled audio must never succeed.
func validateSpeechAudio(body []byte, contentType, format string) error {
	if len(body) == 0 || gjson.ValidBytes(body) {
		return fmt.Errorf("upstream returned empty or invalid speech audio")
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(strings.ToLower(mediaType), "audio/") {
		return fmt.Errorf("upstream speech response has an invalid content type")
	}
	valid := false
	switch strings.ToLower(mediaType) {
	case "audio/mpeg", "audio/mp3":
		valid = validSpeechMP3(body)
	case "audio/wav", "audio/wave", "audio/x-wav":
		valid = len(body) > 44 && string(body[:4]) == "RIFF" && string(body[8:12]) == "WAVE" &&
			uint64(binary.LittleEndian.Uint32(body[4:8]))+8 <= uint64(len(body))
	case "audio/flac", "audio/x-flac":
		valid = len(body) > 42 && string(body[:4]) == "fLaC"
	case "audio/ogg", "audio/opus":
		if len(body) >= 27 && string(body[:4]) == "OggS" && body[4] == 0 {
			header := 27 + int(body[26])
			size := header
			if header <= len(body) {
				for _, segment := range body[27:header] {
					size += int(segment)
				}
				valid = size > header && size <= len(body)
			}
		}
	case "audio/aac", "audio/x-aac":
		if len(body) >= 7 && body[0] == 255 && body[1]&0xf6 == 0xf0 {
			size := int(body[3]&3)<<11 | int(body[4])<<3 | int(body[5])>>5
			valid = size >= 7 && size <= len(body)
		}
	case "audio/pcm", "audio/l16":
		valid = format == "pcm" && len(body) >= 2 && len(body)%2 == 0
	}
	if !valid {
		return fmt.Errorf("upstream returned damaged or unsupported speech audio")
	}
	return nil
}

func validSpeechMP3(body []byte) bool {
	offset := 0
	if len(body) >= 3 && string(body[:3]) == "ID3" {
		if len(body) < 10 {
			return false
		}
		for _, value := range body[6:10] {
			if value > 127 {
				return false
			}
		}
		offset = 10 + int(body[6])<<21 + int(body[7])<<14 + int(body[8])<<7 + int(body[9])
		if body[5]&0x10 != 0 {
			offset += 10
		}
	}
	if offset+4 > len(body) || body[offset] != 255 || body[offset+1]&0xe0 != 0xe0 {
		return false
	}
	version, layer := body[offset+1]>>3&3, body[offset+1]>>1&3
	bitrate, frequency := body[offset+2]>>4&15, body[offset+2]>>2&3
	if version == 1 || layer != 1 || bitrate == 0 || bitrate == 15 || frequency == 3 {
		return false
	}
	kbps := []int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[bitrate]
	hz, factor := []int{44100, 48000, 32000}[frequency], 144000
	if version != 3 {
		kbps = []int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[bitrate]
		hz /= 2
		factor = 72000
		if version == 0 {
			hz /= 2
		}
	}
	return offset+factor*kbps/hz+int(body[offset+2]>>1&1) <= len(body)
}
