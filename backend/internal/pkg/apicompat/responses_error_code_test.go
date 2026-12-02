package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponsesStreamEventUnmarshalNumericCode(t *testing.T) {
	raw := []byte(`{"type":"error","code":1305,"message":"rate limit","sequence_number":1}`)
	var ev ResponsesStreamEvent
	require.NoError(t, json.Unmarshal(raw, &ev))
	require.Equal(t, "error", ev.Type)
	require.Equal(t, "1305", ev.Code)
	require.Equal(t, 1, ev.SequenceNumber)

	out, err := json.Marshal(ev)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(out, &wire))
	require.Equal(t, "1305", wire["code"])
}

func TestResponsesStreamEventUnmarshalCodeVariants(t *testing.T) {
	tests := []struct {
		name     string
		payload  string
		wantCode string
	}{
		{
			name:     "string code",
			payload:  `{"type":"error","code":"rate_limit_exceeded","sequence_number":2}`,
			wantCode: "rate_limit_exceeded",
		},
		{
			name:     "null code",
			payload:  `{"type":"error","code":null,"sequence_number":3}`,
			wantCode: "",
		},
		{
			name:     "absent code",
			payload:  `{"type":"error","sequence_number":4}`,
			wantCode: "",
		},
		{
			name:     "negative numeric code",
			payload:  `{"type":"error","code":-1,"sequence_number":5}`,
			wantCode: "-1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ev ResponsesStreamEvent
			require.NoError(t, json.Unmarshal([]byte(tt.payload), &ev))
			require.Equal(t, tt.wantCode, ev.Code)
		})
	}
}

func TestResponsesStreamEventUnmarshalNestedNumericResponseErrorCode(t *testing.T) {
	raw := []byte(`{"type":"response.failed","response":{"id":"r1","status":"failed","error":{"code":20020,"message":"busy"}}}`)
	var ev ResponsesStreamEvent
	require.NoError(t, json.Unmarshal(raw, &ev))
	require.Equal(t, "response.failed", ev.Type)
	require.NotNil(t, ev.Response)
	require.NotNil(t, ev.Response.Error)
	require.Equal(t, "20020", ev.Response.Error.Code)
	require.Equal(t, "busy", ev.Response.Error.Message)
}

func TestResponsesErrorUnmarshalCodeVariantsAndInvalid(t *testing.T) {
	validTests := []struct {
		name     string
		payload  string
		wantCode string
		wantMsg  string
	}{
		{
			name:     "string code",
			payload:  `{"code":"invalid_api_key","message":"bad key"}`,
			wantCode: "invalid_api_key",
			wantMsg:  "bad key",
		},
		{
			name:     "numeric code",
			payload:  `{"code":20020,"message":"busy"}`,
			wantCode: "20020",
			wantMsg:  "busy",
		},
		{
			name:     "null code",
			payload:  `{"code":null,"message":"empty"}`,
			wantCode: "",
			wantMsg:  "empty",
		},
	}

	for _, tt := range validTests {
		t.Run(tt.name, func(t *testing.T) {
			var e ResponsesError
			require.NoError(t, json.Unmarshal([]byte(tt.payload), &e))
			require.Equal(t, tt.wantCode, e.Code)
			require.Equal(t, tt.wantMsg, e.Message)
		})
	}

	invalidTests := []struct {
		name    string
		payload string
	}{
		{name: "object code", payload: `{"code":{},"message":"bad"}`},
		{name: "boolean code", payload: `{"code":true,"message":"bad"}`},
		{name: "array code", payload: `{"code":[1],"message":"bad"}`},
	}

	for _, tt := range invalidTests {
		t.Run(tt.name, func(t *testing.T) {
			var e ResponsesError
			require.Error(t, json.Unmarshal([]byte(tt.payload), &e))

			var ev ResponsesStreamEvent
			require.Error(t, json.Unmarshal([]byte(tt.payload), &ev))
		})
	}
}

func TestResponsesUnmarshalReusedStructClearsPreviousCode(t *testing.T) {
	var ev ResponsesStreamEvent
	require.NoError(t, json.Unmarshal([]byte(`{"type":"error","code":1305,"sequence_number":1}`), &ev))
	require.Equal(t, "1305", ev.Code)

	require.NoError(t, json.Unmarshal([]byte(`{"type":"response.completed","sequence_number":2}`), &ev))
	require.Equal(t, "", ev.Code)
	require.Equal(t, "response.completed", ev.Type)

	var errObj ResponsesError
	require.NoError(t, json.Unmarshal([]byte(`{"code":1305,"message":"first"}`), &errObj))
	require.Equal(t, "1305", errObj.Code)

	require.NoError(t, json.Unmarshal([]byte(`{"message":"second"}`), &errObj))
	require.Equal(t, "", errObj.Code)
	require.Equal(t, "second", errObj.Message)
}
