package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type modelServicesAdminStub struct {
	service.AdminService
	accounts   []service.Account
	err        error
	stateCalls int
}

func (s *modelServicesAdminStub) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			return &s.accounts[i], nil
		}
	}
	return nil, service.ErrAccountNotFound
}
func (s *modelServicesAdminStub) SetAccountModelServiceEnabled(ctx context.Context, id int64, model string, enabled bool) (*service.Account, error) {
	s.stateCalls++
	if s.err != nil {
		return nil, s.err
	}
	account, err := s.GetAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	patch, _, err := service.PrepareAccountModelServiceState(ctx, account, model, enabled)
	if err != nil {
		return nil, err
	}
	for key, value := range patch {
		account.Extra[key] = value
	}
	return account, nil
}

func (s *modelServicesAdminStub) ListAccountsForSchedulerScoreFilter(context.Context, string, string, string, string, int64, string) ([]service.Account, error) {
	return s.accounts, s.err
}

func modelServicesTestAccount(id int64, name string, groupIDs []int64) service.Account {
	return service.Account{
		ID: id, Name: name, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, GroupIDs: groupIDs,
		Credentials: map[string]any{"api_key": "DO_NOT_EXPOSE", "model_mapping": map[string]any{"embed": "embed", "voice": "voice"}},
		Extra: map[string]any{service.UpstreamModelMetadataExtraKey: map[string]any{
			"source": "upstream", "synced_at": "2026-11-28T00:00:00Z", "catalog_model_ids": []string{"embed", "voice"},
			"models": map[string]any{
				"embed": map[string]any{"id": "embed", "service_kinds": []string{"embeddings"}, "input_modalities": []string{"text"}, "output_modalities": []string{"embeddings"}, "declared_endpoints": []string{"/v1/embeddings"}, "supported_endpoints": []string{"/v1/embeddings"}},
				"voice": map[string]any{"id": "voice", "service_kinds": []string{"tts"}, "output_modalities": []string{"audio"}, "declared_endpoints": []string{"/v1/audio/speech"}, "supported_endpoints": []string{}},
			},
		}},
	}
}

func modelServicesTestRouter(s *modelServicesAdminStub, principal *adminaccess.Principal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	if principal != nil {
		r.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(adminaccess.WithPrincipal(c.Request.Context(), principal))
		})
	}
	h := &AccountHandler{adminService: s}
	r.GET("/api/v1/admin/model-services", h.ListModelServices)
	r.PUT("/api/v1/admin/accounts/:id/model-services", h.SetModelServiceEnabled)
	return r
}

func TestModelServicesListKeepsAccountEntriesAndCountsBeforeKindFilter(t *testing.T) {
	s := &modelServicesAdminStub{accounts: []service.Account{
		modelServicesTestAccount(2, "second", []int64{9}),
		modelServicesTestAccount(1, "first", []int64{8}),
	}}
	r := modelServicesTestRouter(s, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services?service_kind=embeddings&page_size=1", nil))
	require.Equal(t, 200, w.Code, w.Body.String())
	var payload struct {
		Data struct {
			Items []struct {
				AccountID int64           `json:"account_id"`
				ModelID   string          `json:"model_id"`
				LastCall  json.RawMessage `json:"last_call"`
			} `json:"items"`
			Total    int            `json:"total"`
			Page     int            `json:"page"`
			PageSize int            `json:"page_size"`
			Counts   map[string]int `json:"counts"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	require.Len(t, payload.Data.Items, 1)
	require.Equal(t, int64(1), payload.Data.Items[0].AccountID)
	require.Equal(t, "embed", payload.Data.Items[0].ModelID)
	require.Empty(t, payload.Data.Items[0].LastCall, "reading a snapshot must never invent a call observation")
	require.Equal(t, 2, payload.Data.Total)
	require.Equal(t, 2, payload.Data.Counts["embeddings"])
	require.Equal(t, 2, payload.Data.Counts["tts"])
	require.Equal(t, 1, payload.Data.Page)
	require.Equal(t, 1, payload.Data.PageSize)
	require.NotContains(t, w.Body.String(), "DO_NOT_EXPOSE")
}

func TestModelServicesListFiltersAccountGroupSearchAndStatus(t *testing.T) {
	s := &modelServicesAdminStub{accounts: []service.Account{
		modelServicesTestAccount(1, "visible provider", []int64{8}),
		modelServicesTestAccount(2, "other provider", []int64{9}),
	}}
	r := modelServicesTestRouter(s, nil)
	for _, tc := range []struct {
		query string
		total int
	}{
		{"account_id=1", 2},
		{"group_id=9", 2},
		{"account_id=1&group_id=9", 0},
		{"search=VISIBLE", 2},
		{"search=embed", 2},
		{"status=discovered_only", 2},
		{"status=integrated", 2},
	} {
		t.Run(tc.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services?"+tc.query, nil))
			require.Equal(t, 200, w.Code, w.Body.String())
			var payload struct {
				Data struct {
					Total int `json:"total"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
			require.Equal(t, tc.total, payload.Data.Total)
		})
	}
}

func TestModelServicesListHidesDisabledModelsBeforeCountsAndPagination(t *testing.T) {
	first := modelServicesTestAccount(1, "first", nil)
	first.Extra["model_service_disabled_models"] = map[string]any{"embed": true}
	r := modelServicesTestRouter(&modelServicesAdminStub{accounts: []service.Account{first, modelServicesTestAccount(2, "second", nil)}}, nil)
	for _, tc := range []struct {
		query             string
		total, embeddings int
	}{
		{"", 3, 1}, {"&include_hidden=true", 4, 2},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services?page_size=100"+tc.query, nil))
		require.Equal(t, 200, w.Code, w.Body.String())
		var result struct {
			Data struct {
				Total  int            `json:"total"`
				Counts map[string]int `json:"counts"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.Equal(t, tc.total, result.Data.Total)
		require.Equal(t, tc.embeddings, result.Data.Counts["embeddings"])
	}
}

func TestModelServiceStateWriteScopesAndCredentialIsolation(t *testing.T) {
	for _, tc := range []struct {
		name, permission string
		group            int64
		want             int
	}{
		{"write correct group", "accounts.models.write", 8, 200},
		{"read only", "accounts.read", 8, 403},
		{"write other group", "accounts.models.write", 9, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &modelServicesAdminStub{accounts: []service.Account{modelServicesTestAccount(1, "source", []int64{8})}}
			principal := &adminaccess.Principal{Policy: adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{tc.permission}, GroupIDs: []int64{tc.group}, AccountTypes: []string{service.AccountTypeAPIKey}}}}}
			router := modelServicesTestRouter(stub, principal)
			request := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/1/model-services", strings.NewReader(`{"model_id":"embed","enabled":false}`))
			request.Header.Set("Content-Type", "application/json")
			result := httptest.NewRecorder()
			router.ServeHTTP(result, request)
			require.Equal(t, tc.want, result.Code, result.Body.String())
			require.NotContains(t, result.Body.String(), "DO_NOT_EXPOSE")
			if tc.want == 200 {
				require.Equal(t, 1, stub.stateCalls)
				require.Contains(t, result.Body.String(), `"hidden":true`)
			} else {
				require.Zero(t, stub.stateCalls)
			}
		})
	}
}

func TestModelServiceStateRejectsInvalidPayload(t *testing.T) {
	for _, body := range []string{`{}`, `{"model_id":"embed"}`, `{"model_id":"embed","enabled":null}`, `{"model_id":" ","enabled":true}`, `{"model_id":"embed","enabled":"false"}`} {
		stub := &modelServicesAdminStub{accounts: []service.Account{modelServicesTestAccount(1, "source", nil)}}
		request := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/1/model-services", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		modelServicesTestRouter(stub, nil).ServeHTTP(result, request)
		require.Equal(t, 400, result.Code, body)
		require.Zero(t, stub.stateCalls)
	}
}

func TestModelServicesListRestrictedPolicyFiltersRowsAndCounts(t *testing.T) {
	s := &modelServicesAdminStub{accounts: []service.Account{
		modelServicesTestAccount(1, "allowed", []int64{8, 9}),
		modelServicesTestAccount(2, "SECRET_ACCOUNT", []int64{9}),
	}}
	principal := &adminaccess.Principal{Policy: adminaccess.Policy{Rules: []adminaccess.Rule{{
		Permissions: []string{"accounts.read"}, GroupIDs: []int64{8}, AccountTypes: []string{service.AccountTypeAPIKey},
	}}}}
	r := modelServicesTestRouter(s, principal)
	for _, query := range []string{"", "?group_id=9", "?account_id=2"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services"+query, nil))
		require.Equal(t, 200, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "SECRET_ACCOUNT")
		var payload struct {
			Data struct {
				Total  int            `json:"total"`
				Counts map[string]int `json:"counts"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
		if query == "" {
			require.Equal(t, 2, payload.Data.Total)
			require.Equal(t, 1, payload.Data.Counts["embeddings"])
		} else {
			require.Zero(t, payload.Data.Total)
			require.Zero(t, payload.Data.Counts["embeddings"])
		}
	}
}

func TestModelServicesListValidatesQueriesAndRedactsFailures(t *testing.T) {
	r := modelServicesTestRouter(&modelServicesAdminStub{}, nil)
	for _, query := range []string{
		"service_kind=invalid", "status=active", "account_id=0", "account_id=-1", "account_id=x",
		"group_id=-1", "group_id=abc", "page=0", "page=invalid", "page_size=-1", "page_size=201",
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services?"+query, nil))
		require.Equal(t, 400, w.Code, query)
	}
	r = modelServicesTestRouter(&modelServicesAdminStub{err: errors.New("DATABASE_SECRET")}, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services", nil))
	require.Equal(t, 503, w.Code)
	require.NotContains(t, w.Body.String(), "DATABASE_SECRET")
}

type modelServicesObservationStub struct {
	service.AccountRepository
	ids []int64
	err error
}

func (s *modelServicesObservationStub) ListModelServiceCallObservations(_ context.Context, ids []int64) ([]service.ModelServiceCallRecord, error) {
	s.ids = ids
	return []service.ModelServiceCallRecord{{
		AccountID: 1, ModelID: "embed",
		ModelServiceCallObservation: service.ModelServiceCallObservation{
			Status: "success", At: "2026-11-28T00:00:00Z", Endpoint: "/v1/embeddings", Historical: true,
		},
	}}, s.err
}

func TestModelServicesListReadsObservationsOnlyForTheVisiblePage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, fail := range []bool{false, true} {
		repo := &modelServicesObservationStub{}
		if fail {
			repo.err = errors.New("OBSERVATION_DATABASE_SECRET")
		}
		h := &AccountHandler{
			adminService: &modelServicesAdminStub{accounts: []service.Account{
				modelServicesTestAccount(2, "second", nil), modelServicesTestAccount(1, "first", nil),
			}},
			accountTestService: service.NewAccountTestService(repo, nil, nil, nil, nil, nil, nil, nil),
		}
		r := gin.New()
		r.GET("/api/v1/admin/model-services", h.ListModelServices)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services?service_kind=embeddings&page_size=1", nil))
		require.Equal(t, []int64{1}, repo.ids)
		if fail {
			require.Equal(t, 503, w.Code)
			require.NotContains(t, w.Body.String(), "OBSERVATION_DATABASE_SECRET")
			continue
		}
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"last_call":{"status":"success"`)
		require.Contains(t, w.Body.String(), `"historical":true`)
	}
}

func TestModelServicesListDefaultsAndOversizedPageStayEmpty(t *testing.T) {
	r := modelServicesTestRouter(&modelServicesAdminStub{}, nil)
	for _, query := range []string{"", "?page=9223372036854775807&page_size=200"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services"+query, nil))
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"items":[]`)
		require.Contains(t, w.Body.String(), `"total":0`)
		if query == "" {
			require.Contains(t, w.Body.String(), `"page":1`)
			require.Contains(t, w.Body.String(), `"page_size":50`)
		}
	}
}

func TestModelServicesListUsesSelectedPurposeStatusForMixedModels(t *testing.T) {
	account := modelServicesTestAccount(1, "mixed-purpose provider", nil)
	snapshot, ok := account.Extra[service.UpstreamModelMetadataExtraKey].(map[string]any)
	require.True(t, ok)
	snapshot["catalog_model_ids"] = []string{"embed"}
	snapshot["models"] = map[string]any{"embed": map[string]any{
		"id": "embed", "service_kinds": []string{"embeddings", "tts"},
		"declared_endpoints":  []string{"/v1/embeddings", "/v1/audio/speech"},
		"supported_endpoints": []string{"/v1/embeddings", "/v1/audio/speech"},
	}}
	r := modelServicesTestRouter(&modelServicesAdminStub{accounts: []service.Account{account}}, nil)
	for _, tc := range []struct {
		query      string
		total      int
		status     string
		embeddings int
		tts        int
	}{
		{"service_kind=tts", 1, "integrated", 1, 1},
		{"service_kind=tts&status=discovered_only", 0, "", 0, 0},
		{"service_kind=tts&status=integrated", 1, "integrated", 1, 1},
		{"service_kind=embeddings&status=integrated", 1, "integrated", 1, 1},
	} {
		t.Run(tc.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services?"+tc.query, nil))
			require.Equal(t, 200, w.Code, w.Body.String())
			var payload struct {
				Data struct {
					Total int `json:"total"`
					Items []struct {
						IntegrationStatus string `json:"integration_status"`
						BlockingReason    string `json:"blocking_reason"`
					} `json:"items"`
					Counts map[string]int `json:"counts"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
			require.Equal(t, tc.total, payload.Data.Total)
			require.Equal(t, tc.embeddings, payload.Data.Counts["embeddings"])
			require.Equal(t, tc.tts, payload.Data.Counts["tts"])
			if tc.total > 0 {
				require.Equal(t, tc.status, payload.Data.Items[0].IntegrationStatus)
				if tc.status == "discovered_only" {
					require.NotEmpty(t, payload.Data.Items[0].BlockingReason)
				}
			}
		})
	}
}
