package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	freeTTSEdgeVoicesURL  = "https://speech.platform.bing.com/consumer/speech/synthesize/readaloud/voices/list?trustedclienttoken=6A5AA1D4EAFF4E9FB37E23D68491D6F4"
	freeTTSEdgePageURL    = "https://www.bing.com/translator"
	freeTTSEdgeSpeechURL  = "https://www.bing.com/tfettts?isVertical=1&IG=1&IID=translator.5023&SFX=1"
	freeTTSGooglePageURL  = "https://translate.google.com/?hl=en"
	freeTTSGoogleBatchURL = "https://translate.google.com/_/TranslateWebserverUi/data/batchexecute"
	freeTTSUserAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	freeTTSBodyLimit      = 32 << 20
)

var (
	freeTTSIdentifier         = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*(?:-[A-Za-z0-9]+)*$`)
	freeTTSEdgeToken          = regexp.MustCompile(`params_AbusePreventionHelper\s*=\s*\[\s*(\d+)\s*,\s*"([^"]+)"\s*,`)
	freeTTSGoogleLanguageData = regexp.MustCompile(`['"](ds:\d+)['"]\s*:\s*\{\s*id:\s*'ycyxUb'`)
	freeTTSGoogleSession      = regexp.MustCompile(`"FdrFJe"\s*:\s*"([^"]+)"`)
	freeTTSGoogleBuild        = regexp.MustCompile(`"cfb2h"\s*:\s*"([^"]+)"`)
)

func isFreeTTSAccount(account *Account) bool {
	if account == nil || account.Platform != PlatformOpenAI || account.Type != AccountTypeAPIKey {
		return false
	}
	provider := account.GetCredential("media_provider")
	return provider == "edge-tts" || provider == "google-tts"
}

type freeTTSUpstreamError struct {
	status  int
	message string
	headers http.Header
}

func (e *freeTTSUpstreamError) Error() string { return e.message }

// Fixed origins keep this keyless adapter separate from account base URLs and
// credentials. Every call still uses the shared upstream and account proxy.
func freeTTSRequest(ctx context.Context, upstream HTTPUpstream, account *Account, method, target string, form url.Values, headers http.Header) ([]byte, http.Header, error) {
	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", freeTTSUserAgent)
	req.Header.Set("Accept", "*/*")
	for key, values := range headers {
		req.Header[key] = slices.Clone(values)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	if upstream == nil {
		return nil, nil, fmt.Errorf("free TTS upstream is not configured")
	}
	resp, err := upstream.Do(req, proxyURL, account.ID, account.Concurrency)
	if err != nil {
		return nil, nil, fmt.Errorf("free TTS upstream request failed: %s", sanitizeUpstreamErrorMessage(err.Error()))
	}
	if resp == nil || resp.Body == nil {
		return nil, nil, fmt.Errorf("free TTS upstream returned no response")
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, freeTTSBodyLimit+1))
	if err != nil {
		return nil, resp.Header, fmt.Errorf("read free TTS response: %w", err)
	}
	if len(body) > freeTTSBodyLimit {
		return nil, resp.Header, fmt.Errorf("free TTS response exceeds size limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status := resp.StatusCode
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		message := strings.TrimSpace(extractUpstreamErrorMessage(body))
		if message == "" {
			message = fmt.Sprintf("free TTS upstream HTTP %d", resp.StatusCode)
		}
		return nil, resp.Header, &freeTTSUpstreamError{status: status, message: sanitizeUpstreamErrorMessage(message), headers: resp.Header}
	}
	if status, failed := openAIEmbeddingsBusinessErrorStatus(body); failed {
		message := firstNonEmptyString(extractUpstreamErrorMessage(body), "free TTS upstream business error")
		return nil, resp.Header, &freeTTSUpstreamError{status: status, message: sanitizeUpstreamErrorMessage(message), headers: resp.Header}
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, resp.Header, &freeTTSUpstreamError{status: http.StatusBadGateway, message: "free TTS upstream returned an empty response", headers: resp.Header}
	}
	return body, resp.Header, nil
}

func (s *AccountTestService) fetchFreeTTSModelCatalog(ctx context.Context, account *Account) ([]string, []byte, error) {
	if s == nil || s.httpUpstream == nil {
		return nil, nil, fmt.Errorf("free TTS HTTP client is unavailable")
	}
	if !isFreeTTSAccount(account) {
		return nil, nil, fmt.Errorf("not a supported free TTS account")
	}
	provider := account.GetCredential("media_provider")
	target := freeTTSEdgeVoicesURL
	if provider == "google-tts" {
		target = freeTTSGooglePageURL
	}
	body, _, err := freeTTSRequest(ctx, s.httpUpstream, account, http.MethodGet, target, nil, nil)
	if err != nil {
		return nil, nil, err
	}
	names := make(map[string]string)
	if provider == "edge-tts" {
		var voices []struct {
			ShortName    string
			FriendlyName string
			Locale       string
			Gender       string
		}
		if err := json.Unmarshal(body, &voices); err != nil || voices == nil {
			return nil, nil, fmt.Errorf("invalid Edge voice catalog")
		}
		for _, voice := range voices {
			if !freeTTSIdentifier.MatchString(voice.ShortName) || voice.Locale == "" {
				return nil, nil, fmt.Errorf("invalid Edge voice catalog entry")
			}
			if _, exists := names[voice.ShortName]; exists {
				return nil, nil, fmt.Errorf("duplicate Edge voice catalog entry")
			}
			names[voice.ShortName] = firstNonEmptyString(voice.FriendlyName, voice.ShortName)
		}
	} else {
		// ycyxUb is the page's speech-supported language data, distinct from
		// the much larger translation-language picker.
		key := freeTTSGoogleLanguageData.FindSubmatch(body)
		if len(key) != 2 {
			return nil, nil, fmt.Errorf("Google TTS supported language data is unavailable")
		}
		callback := regexp.MustCompile(`AF_initDataCallback\(\{key:\s*'` + regexp.QuoteMeta(string(key[1])) + `'[^<]*?\bdata:\s*`)
		location := callback.FindIndex(body)
		if location == nil {
			return nil, nil, fmt.Errorf("Google TTS supported language callback is unavailable")
		}
		var data [][][]json.RawMessage
		if err := json.NewDecoder(bytes.NewReader(body[location[1]:])).Decode(&data); err != nil || len(data) != 1 {
			return nil, nil, fmt.Errorf("Google TTS supported language data is invalid")
		}
		for _, pair := range data[0] {
			var id string
			var limit int
			if len(pair) != 2 || json.Unmarshal(pair[0], &id) != nil || json.Unmarshal(pair[1], &limit) != nil ||
				!freeTTSIdentifier.MatchString(id) || id == "auto" || limit <= 0 {
				return nil, nil, fmt.Errorf("Google TTS supported language entry is invalid")
			}
			names[id] = id
		}
	}
	ids := make([]string, 0, len(names))
	for id := range names {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	entries := make([]map[string]any, 0, len(ids))
	source := provider + ".voices"
	if provider == "google-tts" {
		source = provider + ".languages"
	}
	for _, id := range ids {
		entries = append(entries, map[string]any{
			"id": id, "object": "model", "owned_by": provider, "display_name": names[id],
			"service_kinds": []string{"tts"}, "input_modalities": []string{"text"}, "output_modalities": []string{"speech"},
			"declared_endpoints": []string{"/v1/audio/speech"}, "supported_endpoints": []string{"/v1/audio/speech"},
			"classification_source": source, "pricing_labels": []string{"免费"},
			"description": "model ID is the voice/language; voice must be omitted or match model; MP3 only",
		})
	}
	raw, err := json.Marshal(map[string]any{"object": "list", "data": entries})
	if err != nil {
		return nil, nil, err
	}
	return ids, raw, nil
}

func (s *OpenAIGatewayService) forwardFreeTTSAudio(ctx context.Context, c *gin.Context, account *Account, body []byte, upstreamModel string) (*OpenAIForwardResult, error) {
	start := time.Now()
	fail := func(status int, message string, headers http.Header) (*OpenAIForwardResult, error) {
		if retry := headers.Get("Retry-After"); retry != "" {
			c.Header("Retry-After", retry)
		}
		message = sanitizeUpstreamErrorMessage(message)
		recordOpenAIEmbeddingsResponseError(c, account, &http.Response{Header: headers}, status, message)
		writeOpenAIEmbeddingsError(c, status, "upstream_error", message)
		return nil, errors.New(message)
	}
	if !isFreeTTSAccount(account) {
		return fail(http.StatusBadRequest, "unsupported free TTS account", nil)
	}
	for key := range gjson.ParseBytes(body).Map() {
		switch key {
		case "model", "input", "voice", "response_format", "speed", "stream", "user":
		default:
			return fail(http.StatusBadRequest, "this speech source does not support parameter "+key, nil)
		}
	}
	input := gjson.GetBytes(body, "input")
	if !gjson.ValidBytes(body) || input.Type != gjson.String || strings.TrimSpace(input.String()) == "" || !utf8.ValidString(input.String()) {
		return fail(http.StatusBadRequest, "input must be a nonempty UTF-8 string", nil)
	}
	if !freeTTSIdentifier.MatchString(upstreamModel) {
		return fail(http.StatusBadRequest, "invalid voice or language model", nil)
	}
	voice := gjson.GetBytes(body, "voice")
	if voice.Exists() && (voice.Type != gjson.String || (voice.String() != "" && voice.String() != upstreamModel)) {
		return fail(http.StatusBadRequest, "voice must match the selected model or be omitted", nil)
	}
	format := gjson.GetBytes(body, "response_format")
	if format.Exists() && (format.Type != gjson.String || format.String() != "mp3") {
		return fail(http.StatusBadRequest, "this source supports response_format=mp3 only", nil)
	}
	stream := gjson.GetBytes(body, "stream")
	if stream.Exists() && (stream.Type != gjson.False) {
		return fail(http.StatusBadRequest, "streaming speech is unavailable", nil)
	}
	provider := account.GetCredential("media_provider")
	speed := 1.0
	if value := gjson.GetBytes(body, "speed"); value.Exists() {
		speed = value.Float()
		if value.Type != gjson.Number || math.IsNaN(speed) || math.IsInf(speed, 0) || speed < 0.25 || speed > 4 {
			return fail(http.StatusBadRequest, "speed must be a number between 0.25 and 4", nil)
		}
	}
	if provider == "google-tts" && speed != 1 {
		return fail(http.StatusBadRequest, "Google Translate TTS supports speed=1 only", nil)
	}
	var audio []byte
	var headers http.Header
	var err error
	if provider == "edge-tts" {
		audio, headers, err = synthesizeFreeTTSEdge(ctx, s.httpUpstream, account, input.String(), upstreamModel, speed)
	} else {
		audio, headers, err = synthesizeFreeTTSGoogle(ctx, s.httpUpstream, account, input.String(), upstreamModel)
	}
	if err != nil {
		status := http.StatusBadGateway
		var upstreamErr *freeTTSUpstreamError
		if errors.As(err, &upstreamErr) {
			status = upstreamErr.status
			headers = upstreamErr.headers
		}
		return fail(status, err.Error(), headers)
	}
	if err := validateSpeechAudio(audio, "audio/mpeg", "mp3"); err != nil {
		return fail(http.StatusBadGateway, err.Error(), headers)
	}
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "audio/mpeg", audio)
	return &OpenAIForwardResult{
		RequestID: headers.Get("x-request-id"), UpstreamHeaders: headers,
		Model: gjson.GetBytes(body, "model").String(), BillingModel: upstreamModel, UpstreamModel: upstreamModel,
		UpstreamEndpoint: "/v1/audio/speech", Duration: time.Since(start),
		AudioUsage: &AudioUsage{Mode: "tts", DurationOrUnits: float64(utf8.RuneCountInString(input.String())) / 1e6},
	}, nil
}

func synthesizeFreeTTSEdge(ctx context.Context, upstream HTTPUpstream, account *Account, text, voice string, speed float64) ([]byte, http.Header, error) {
	page, headers, err := freeTTSRequest(ctx, upstream, account, http.MethodGet, freeTTSEdgePageURL, nil, nil)
	if err != nil {
		return nil, headers, err
	}
	token := freeTTSEdgeToken.FindSubmatch(page)
	if len(token) != 3 {
		return nil, headers, fmt.Errorf("Bing translator token is unavailable")
	}
	cookies := (&http.Response{Header: headers}).Cookies()
	cookieParts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		cookieParts = append(cookieParts, cookie.Name+"="+cookie.Value)
	}
	parts := strings.Split(voice, "-")
	if len(parts) < 3 {
		return nil, headers, fmt.Errorf("invalid Edge voice model")
	}
	locale := strings.Join(parts[:2], "-")
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(text)); err != nil {
		return nil, headers, fmt.Errorf("invalid SSML input: %w", err)
	}
	ssml := fmt.Sprintf("<speak version='1.0' xml:lang='%s'><voice xml:lang='%s' name='%s'><prosody rate='%.2f%%'>%s</prosody></voice></speak>", locale, locale, voice, (speed-1)*100, escaped.String())
	form := url.Values{"ssml": {ssml}, "key": {string(token[1])}, "token": {string(token[2])}}
	audio, headers, err := freeTTSRequest(ctx, upstream, account, http.MethodPost, freeTTSEdgeSpeechURL, form, http.Header{
		"Origin": {"https://www.bing.com"}, "Referer": {freeTTSEdgePageURL}, "Cookie": {strings.Join(cookieParts, "; ")},
	})
	if err != nil {
		return nil, headers, err
	}
	if err := validateSpeechAudio(audio, headers.Get("Content-Type"), "mp3"); err != nil {
		return nil, headers, fmt.Errorf("Bing TTS returned invalid audio: %w", err)
	}
	return audio, headers, nil
}

func synthesizeFreeTTSGoogle(ctx context.Context, upstream HTTPUpstream, account *Account, text, language string) ([]byte, http.Header, error) {
	page, headers, err := freeTTSRequest(ctx, upstream, account, http.MethodGet, freeTTSGooglePageURL, nil, nil)
	if err != nil {
		return nil, headers, err
	}
	session, build := freeTTSGoogleSession.FindSubmatch(page), freeTTSGoogleBuild.FindSubmatch(page)
	if len(session) != 2 || len(build) != 2 {
		return nil, headers, fmt.Errorf("Google Translate session is unavailable")
	}
	query := url.Values{"rpcids": {"jQ1olc"}, "f.sid": {string(session[1])}, "bl": {string(build[1])}, "hl": {language},
		"soc-app": {"1"}, "soc-platform": {"1"}, "soc-device": {"1"}, "_reqid": {strconv.FormatInt(time.Now().UnixMilli()%100000000, 10)}, "rt": {"c"}}
	payload, _ := json.Marshal([]any{text, language, nil, "undefined", []int{0}})
	request, _ := json.Marshal([]any{[]any{[]any{"jQ1olc", string(payload), nil, "generic"}}})
	body, headers, err := freeTTSRequest(ctx, upstream, account, http.MethodPost, freeTTSGoogleBatchURL+"?"+query.Encode(), url.Values{"f.req": {string(request)}}, http.Header{"Referer": {freeTTSGooglePageURL}})
	if err != nil {
		return nil, headers, err
	}
	audio, err := parseFreeTTSGoogleAudio(body)
	return audio, headers, err
}

func parseFreeTTSGoogleAudio(body []byte) ([]byte, error) {
	// batchexecute uses an anti-XSSI prefix followed by optional byte counts and
	// JSON frames. Match the RPC record instead of depending on a line number.
	for _, line := range bytes.Split(body, []byte("\n")) {
		var records []json.RawMessage
		if json.Unmarshal(bytes.TrimSpace(line), &records) != nil {
			continue
		}
		for _, raw := range records {
			var record []json.RawMessage
			if json.Unmarshal(raw, &record) != nil || len(record) < 3 {
				continue
			}
			var kind, rpc, value string
			if json.Unmarshal(record[0], &kind) != nil || kind != "wrb.fr" || json.Unmarshal(record[1], &rpc) != nil || rpc != "jQ1olc" || json.Unmarshal(record[2], &value) != nil {
				continue
			}
			var values []json.RawMessage
			if json.Unmarshal([]byte(value), &values) != nil || len(values) == 0 {
				return nil, fmt.Errorf("Google TTS returned invalid audio payload")
			}
			var encoded string
			if json.Unmarshal(values[0], &encoded) != nil || encoded == "" {
				return nil, fmt.Errorf("Google TTS returned no audio")
			}
			audio, err := base64.StdEncoding.Strict().DecodeString(encoded)
			if err != nil || len(audio) == 0 {
				return nil, fmt.Errorf("Google TTS returned invalid base64 audio")
			}
			return audio, nil
		}
	}
	return nil, fmt.Errorf("Google TTS returned no speech RPC audio")
}
