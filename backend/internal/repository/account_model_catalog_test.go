package repository

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
)

func TestPersistUpstreamModelCatalogUsesLatestAliasesAndPreservesOtherConfig(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	currentCredentials := `{"api_key":"sk-test","base_url":"https://upstream.example","header_overrides":{"X-New":"keep"},"model_mapping":{"new-alias":"embed-current","retired-alias":"retired"}}`
	currentExtra := `{"unrelated":{"latest":true},"upstream_model_metadata":{"source":"old","models":{},"catalog_model_ids":["retired"]}}`
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey, currentCredentials, currentExtra, nil, nil)
	mock.ExpectQuery(`(?s)UPDATE accounts.*`+regexp.QuoteMeta(`extra = jsonb_set(COALESCE(extra, '{}'::jsonb), '{upstream_model_metadata}', $2::jsonb, true)`)+
		`.*`+regexp.QuoteMeta(`credentials = jsonb_set(COALESCE(credentials, '{}'::jsonb), '{model_mapping}', $3::jsonb, true)`)+`.*RETURNING updated_at`).
		WithArgs(int64(27), catalogJSON(`{"source":"upstream","synced_at":"now","models":{"embed-current":{"id":"embed-current"}},"catalog_model_ids":["embed-current"]}`), catalogJSON(`{"new-alias":"embed-current","embed-current":"embed-current"}`)).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)))
	expectModelCatalogGroups(mock)
	expectModelCatalogOutbox(mock)
	mock.ExpectCommit()

	got, err := repo.PersistUpstreamModelCatalog(context.Background(), modelCatalogExpectedAccount(), modelCatalogSnapshot(), []string{"embed-current"}, true)

	require.NoError(t, err)
	require.Equal(t, "latest-name", got.Name)
	require.Equal(t, map[string]any{"X-New": "keep"}, got.Credentials["header_overrides"])
	require.Equal(t, map[string]any{"latest": true}, got.Extra["unrelated"])
	require.Equal(t, map[string]string{"new-alias": "embed-current", "embed-current": "embed-current"}, got.GetModelMapping())
	require.Equal(t, []string{"embed-current"}, got.GetUpstreamModelMetadataSnapshot().CatalogModelIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPersistUpstreamModelCatalogGrokObservationUsesSameUpdate(t *testing.T) {
	for _, syncScheduling := range []bool{true, false} {
		t.Run(map[bool]string{true: "catalog and mapping", false: "capabilities only"}[syncScheduling], func(t *testing.T) {
			repo, mock := newModelCatalogRepo(t, nil)
			expected := modelCatalogExpectedAccount()
			expected.Platform = service.PlatformGrok
			observation := modelCatalogGrokObservation(t)
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type,
				`{"api_key":"sk-test","base_url":"https://upstream.example","model_mapping":{"latest":"embed-current"}}`,
				`{"unrelated":{"keep":true},"grok_observed_models":{"models":["previous"],"fetched_at":"2026-11-29T03:00:01Z","success_started_at":"2026-11-29T03:00:00Z","last_attempt":{"started_at":"2026-11-29T05:00:00Z","finished_at":"2026-11-29T05:00:01Z","status":"failed","error_code":"transport"}}}`, nil, nil)
			observationArg := catalogJSON(`{"grok_observed_models":{"models":["embed-current"],"fetched_at":"2026-11-29T04:00:01Z","success_started_at":"2026-11-29T04:00:00Z","scope":` +
				modelCatalogJSON(t, observation.Attempt.Scope) + `,"last_attempt":{"started_at":"2026-11-29T05:00:00Z","finished_at":"2026-11-29T05:00:01Z","status":"failed","error_code":"transport"}}}`)
			if syncScheduling {
				mock.ExpectQuery(`(?s)UPDATE accounts.*SET extra = jsonb_set.*`+regexp.QuoteMeta(`|| $4::jsonb`)+`.*credentials = jsonb_set.*RETURNING updated_at`).
					WithArgs(int64(27), sqlmock.AnyArg(), catalogJSON(`{"latest":"embed-current","embed-current":"embed-current"}`), observationArg).
					WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
			} else {
				mock.ExpectQuery(`(?s)UPDATE accounts.*SET extra = jsonb_set.*`+regexp.QuoteMeta(`|| $3::jsonb`)+`.*RETURNING updated_at`).
					WithArgs(int64(27), sqlmock.AnyArg(), observationArg).
					WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
			}
			expectModelCatalogGroups(mock)
			expectModelCatalogOutbox(mock)
			mock.ExpectCommit()

			got, err := repo.PersistUpstreamModelCatalog(service.WithUpstreamModelCatalogGrokObservation(context.Background(), observation),
				expected, modelCatalogSnapshot(), []string{"embed-current"}, syncScheduling)

			require.NoError(t, err)
			require.Equal(t, map[string]any{"keep": true}, got.Extra["unrelated"])
			require.JSONEq(t, string(observationArg), `{"grok_observed_models":`+modelCatalogJSON(t, got.Extra["grok_observed_models"])+`}`)
			require.Contains(t, got.GetUpstreamModelMetadataSnapshot().Models, "embed-current")
			require.Equal(t, "embed-current", got.GetModelMapping()["latest"])
			require.Nil(t, expected.Extra)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestPersistUpstreamModelCatalogGrokObservationRollsBack(t *testing.T) {
	for _, failAt := range []string{"update", "outbox", "commit"} {
		t.Run(failAt, func(t *testing.T) {
			cache := &modelCatalogCacheSpy{}
			repo, mock := newModelCatalogRepo(t, cache)
			expected := modelCatalogExpectedAccount()
			expected.Platform = service.PlatformGrok
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type,
				`{"api_key":"sk-test","base_url":"https://upstream.example"}`, `{}`, nil, nil)
			update := mock.ExpectQuery(`(?s)UPDATE accounts.*SET extra = jsonb_set.*`+regexp.QuoteMeta(`|| $4::jsonb`)+`.*credentials = jsonb_set.*RETURNING updated_at`).
				WithArgs(int64(27), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg())
			if failAt == "update" {
				update.WillReturnError(errors.New("update failed"))
			} else {
				update.WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
				expectModelCatalogGroups(mock)
				outbox := mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox"))
				if failAt == "outbox" {
					outbox.WillReturnError(errors.New("outbox failed"))
				} else {
					outbox.WillReturnResult(sqlmock.NewResult(1, 1))
					mock.ExpectCommit().WillReturnError(errors.New("commit failed"))
				}
			}
			if failAt != "commit" {
				mock.ExpectRollback()
			}

			got, err := repo.PersistUpstreamModelCatalog(service.WithUpstreamModelCatalogGrokObservation(context.Background(), modelCatalogGrokObservation(t)),
				expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

			require.EqualError(t, err, failAt+" failed")
			require.Nil(t, got)
			require.Nil(t, expected.Extra)
			require.Zero(t, cache.writes)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func modelCatalogGrokObservation(t *testing.T) *service.GrokCatalogObservation {
	t.Helper()
	scope, err := service.NewGrokCatalogScope(27, service.AccountTypeAPIKey, "https://upstream.example/v1/models")
	require.NoError(t, err)
	return &service.GrokCatalogObservation{
		Models: []string{"embed-current"},
		Attempt: service.GrokCatalogAttempt{
			StartedAt: "2026-11-29T04:00:00Z", FinishedAt: "2026-11-29T04:00:01Z", Status: "success", Scope: scope,
		},
	}
}

func modelCatalogJSON(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	require.NoError(t, err)
	return string(body)
}

func TestPersistUpstreamModelCatalogRejectsChangedIdentity(t *testing.T) {
	tests := []struct {
		name        string
		platform    string
		accountType string
		credentials string
		proxyID     any
	}{
		{"platform", service.PlatformAnthropic, service.AccountTypeAPIKey, `{"api_key":"sk-test","base_url":"https://upstream.example"}`, nil},
		{"type", service.PlatformOpenAI, service.AccountTypeOAuth, `{"api_key":"sk-test","base_url":"https://upstream.example"}`, nil},
		{"api key", service.PlatformOpenAI, service.AccountTypeAPIKey, `{"api_key":"changed","base_url":"https://upstream.example"}`, nil},
		{"base URL", service.PlatformOpenAI, service.AccountTypeAPIKey, `{"api_key":"sk-test","base_url":"https://changed.example"}`, nil},
		{"proxy ID", service.PlatformOpenAI, service.AccountTypeAPIKey, `{"api_key":"sk-test","base_url":"https://upstream.example"}`, int64(9)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, mock := newModelCatalogRepo(t, nil)
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, tt.platform, tt.accountType, tt.credentials, `{}`, tt.proxyID, nil)
			mock.ExpectRollback()

			got, err := repo.PersistUpstreamModelCatalog(context.Background(), modelCatalogExpectedAccount(), modelCatalogSnapshot(), []string{"embed-current"}, true)

			require.ErrorIs(t, err, service.ErrUpstreamModelCatalogIdentityChanged)
			require.Nil(t, got)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestPersistUpstreamModelCatalogRejectsChangedAdaptiveDiscoveryBase(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	expected := modelCatalogExpectedAccount()
	expected.Platform = service.PlatformZhipu
	expected.Credentials["api_protocol"] = service.APIProtocolAdaptive
	expected.Credentials["api_base_urls"] = map[string]any{
		service.APIProtocolChatCompletions: "https://initial.example/v1",
		service.APIProtocolAnthropic:       "https://messages.example",
	}
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type,
		`{"api_key":"sk-test","base_url":"https://upstream.example","api_protocol":"adaptive","api_base_urls":{"chat_completions":"https://changed.example/v1","anthropic":"https://messages.example"}}`,
		`{}`, nil, nil)
	mock.ExpectRollback()

	got, err := repo.PersistUpstreamModelCatalog(context.Background(), expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

	require.ErrorIs(t, err, service.ErrUpstreamModelCatalogIdentityChanged)
	require.Nil(t, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPersistUpstreamModelCatalogAllowsUnrelatedAdaptiveEndpointEdits(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	expected := modelCatalogExpectedAccount()
	expected.Platform = service.PlatformZhipu
	expected.Credentials["api_protocol"] = service.APIProtocolAdaptive
	expected.Credentials["api_base_urls"] = map[string]any{
		service.APIProtocolChatCompletions: "https://initial.example/v1",
		service.APIProtocolAnthropic:       "https://messages.example",
	}
	expected.Credentials["header_override_enabled"] = true
	expected.Credentials["header_overrides"] = map[string]any{
		"authorization": "Bearer ignored-old",
		"x-api-key":     "ignored-old",
		"X-Unrelated":   "old",
	}
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type,
		`{"api_key":"sk-test","base_url":"https://upstream.example","api_protocol":"adaptive","api_base_urls":{"chat_completions":"https://initial.example/v1","anthropic":"https://new-messages.example"},"header_override_enabled":true,"header_overrides":{"authorization":"Bearer ignored-new","x-api-key":"ignored-new","X-New":"kept"},"model_mapping":{"latest":"embed-current"}}`,
		`{}`, nil, nil)
	mock.ExpectQuery(`(?s)UPDATE accounts.*RETURNING updated_at`).
		WithArgs(int64(27), sqlmock.AnyArg(), catalogJSON(`{"latest":"embed-current","embed-current":"embed-current"}`)).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
	expectModelCatalogGroups(mock)
	expectModelCatalogOutbox(mock)
	mock.ExpectCommit()

	got, err := repo.PersistUpstreamModelCatalog(context.Background(), expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

	require.NoError(t, err)
	require.Equal(t, map[string]any{
		service.APIProtocolChatCompletions: "https://initial.example/v1",
		service.APIProtocolAnthropic:       "https://new-messages.example",
	}, got.Credentials["api_base_urls"])
	require.Equal(t, "kept", got.GetHeaderOverrides()["x-new"])
	require.NotContains(t, got.GetHeaderOverrides(), "authorization")
	require.NotContains(t, got.GetHeaderOverrides(), "x-api-key")
	require.Equal(t, "embed-current", got.GetModelMapping()["latest"])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPersistUpstreamModelCatalogRejectsChangedOAuthRequestIdentity(t *testing.T) {
	for _, tt := range []struct {
		name        string
		credentials string
	}{
		{"ChatGPT account", `{"access_token":"parent-token","chatgpt_account_id":"changed"}`},
		{"FedRAMP account", `{"access_token":"parent-token","chatgpt_account_id":"parent-identity","chatgpt_account_is_fedramp":true}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, mock := newModelCatalogRepo(t, nil)
			expected := modelCatalogExpectedParent()
			expected.ID = 27
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type, tt.credentials, `{}`, nil, nil)
			mock.ExpectRollback()

			got, err := repo.PersistUpstreamModelCatalog(context.Background(), expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

			require.ErrorIs(t, err, service.ErrUpstreamModelCatalogIdentityChanged)
			require.Nil(t, got)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestPersistUpstreamModelCatalogRejectsChangedAnthropicAuthenticationScheme(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	expected := modelCatalogExpectedAccount()
	expected.Platform = service.PlatformAnthropic
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type,
		`{"api_key":"sk-test","base_url":"https://upstream.example"}`, `{"anthropic_apikey_auth_scheme":"authorization_bearer"}`, nil, nil)
	mock.ExpectRollback()

	got, err := repo.PersistUpstreamModelCatalog(context.Background(), expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

	require.ErrorIs(t, err, service.ErrUpstreamModelCatalogIdentityChanged)
	require.Nil(t, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPersistUpstreamModelCatalogRejectsChangedProviderDiscoveryCredentials(t *testing.T) {
	for _, tt := range []struct {
		name        string
		platform    string
		accountType string
		expected    string
		current     string
	}{
		{"Agent Identity private key", service.PlatformOpenAI, service.AccountTypeOAuth,
			`{"auth_mode":"agentIdentity","agent_private_key":"initial","agent_runtime_id":"runtime","task_id":"task"}`,
			`{"auth_mode":"agentIdentity","agent_private_key":"changed","agent_runtime_id":"runtime","task_id":"task"}`},
		{"Agent Identity runtime", service.PlatformOpenAI, service.AccountTypeOAuth,
			`{"auth_mode":"agentIdentity","agent_private_key":"initial","agent_runtime_id":"runtime","task_id":"task"}`,
			`{"auth_mode":"agentIdentity","agent_private_key":"initial","agent_runtime_id":"changed","task_id":"task"}`},
		{"Agent Identity task", service.PlatformOpenAI, service.AccountTypeOAuth,
			`{"auth_mode":"agentIdentity","agent_private_key":"initial","agent_runtime_id":"runtime","task_id":"task"}`,
			`{"auth_mode":"agentIdentity","agent_private_key":"initial","agent_runtime_id":"runtime","task_id":"changed"}`},
		{"Vertex nested service account JSON", service.PlatformGemini, service.AccountTypeServiceAccount,
			`{"service_account_json":{"client_email":"initial","private_key":"key","project_id":"project"}}`,
			`{"service_account_json":{"client_email":"changed","private_key":"key","project_id":"project"}}`},
		{"Vertex nested legacy service account", service.PlatformGemini, service.AccountTypeServiceAccount,
			`{"service_account":{"client_email":"initial","private_key":"key","project_id":"project"}}`,
			`{"service_account":{"client_email":"changed","private_key":"key","project_id":"project"}}`},
		{"Vertex location", service.PlatformGemini, service.AccountTypeServiceAccount,
			`{"service_account_json":{"client_email":"initial","private_key":"key","project_id":"project"},"location":"us-central1"}`,
			`{"service_account_json":{"client_email":"initial","private_key":"key","project_id":"project"},"location":"europe-west1"}`},
		{"Grok subject", service.PlatformGrok, service.AccountTypeOAuth,
			`{"access_token":"token","sub":"initial","email":"test@example.com"}`,
			`{"access_token":"token","sub":"changed","email":"test@example.com"}`},
		{"Grok email", service.PlatformGrok, service.AccountTypeOAuth,
			`{"access_token":"token","sub":"initial","email":"old@example.com"}`,
			`{"access_token":"token","sub":"initial","email":"new@example.com"}`},
		{"Antigravity endpoint tier", service.PlatformAntigravity, service.AccountTypeOAuth,
			`{"access_token":"token","plan_type":"free"}`,
			`{"access_token":"token","plan_type":"pro"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, mock := newModelCatalogRepo(t, nil)
			expected := &service.Account{ID: 27, Platform: tt.platform, Type: tt.accountType}
			require.NoError(t, json.Unmarshal([]byte(tt.expected), &expected.Credentials))
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, tt.platform, tt.accountType, tt.current, `{}`, nil, nil)
			mock.ExpectRollback()

			got, err := repo.PersistUpstreamModelCatalog(context.Background(), expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

			require.ErrorIs(t, err, service.ErrUpstreamModelCatalogIdentityChanged)
			require.Nil(t, got)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestPersistUpstreamModelCatalogRejectsChangedProxyConnection(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	proxyID := int64(9)
	expected := modelCatalogExpectedAccount()
	expected.ProxyID = &proxyID
	expected.Proxy = &service.Proxy{ID: proxyID, Protocol: "http", Host: "127.0.0.1", Port: 3128, Status: service.StatusActive}
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type, `{"api_key":"sk-test","base_url":"https://upstream.example"}`, `{}`, proxyID, nil)
	mock.ExpectQuery(`(?s)SELECT protocol, host, port.*FROM proxies.*FOR SHARE`).
		WithArgs(proxyID).
		WillReturnRows(sqlmock.NewRows([]string{"protocol", "host", "port", "username", "password", "status"}).
			AddRow("http", "127.0.0.2", 3128, "", "", service.StatusActive))
	mock.ExpectRollback()

	got, err := repo.PersistUpstreamModelCatalog(context.Background(), expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

	require.ErrorIs(t, err, service.ErrUpstreamModelCatalogIdentityChanged)
	require.Nil(t, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPersistUpstreamModelCatalogCapabilitiesPreserveAuthoritativeEmptyAndMapping(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey,
		`{"api_key":"sk-test","base_url":"https://upstream.example","model_mapping":{"manual":"kept"}}`,
		`{"unrelated":true,"upstream_model_metadata":{"source":"latest","models":{},"catalog_model_ids":[]}}`, nil, nil)
	mock.ExpectQuery(`(?s)UPDATE accounts\s+SET extra = jsonb_set.*RETURNING updated_at`).
		WithArgs(int64(27), catalogJSON(`{"source":"upstream","synced_at":"now","models":{"embed-current":{"id":"embed-current"}},"catalog_model_ids":[]}`)).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
	expectModelCatalogGroups(mock)
	expectModelCatalogOutbox(mock)
	mock.ExpectCommit()

	got, err := repo.PersistUpstreamModelCatalog(context.Background(), modelCatalogExpectedAccount(), modelCatalogSnapshot(), []string{"embed-current"}, false)

	require.NoError(t, err)
	require.Equal(t, map[string]string{"manual": "kept"}, got.GetModelMapping())
	require.NotNil(t, got.GetUpstreamModelMetadataSnapshot().CatalogModelIDs)
	require.Empty(t, got.GetUpstreamModelMetadataSnapshot().CatalogModelIDs)
	require.Equal(t, true, got.Extra["unrelated"])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPersistUpstreamModelCatalogEmptyDirectoryWritesEmptyMapping(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey,
		`{"api_key":"sk-test","base_url":"https://upstream.example","model_mapping":{"old":"retired"}}`, `{}`, nil, nil)
	mock.ExpectQuery(`(?s)UPDATE accounts.*credentials.*RETURNING updated_at`).
		WithArgs(int64(27), catalogJSON(`{"source":"upstream","synced_at":"now","models":{},"catalog_model_ids":[]}`), catalogJSON(`{}`)).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
	expectModelCatalogGroups(mock)
	expectModelCatalogOutbox(mock)
	mock.ExpectCommit()

	got, err := repo.PersistUpstreamModelCatalog(context.Background(), modelCatalogExpectedAccount(), service.UpstreamModelMetadataSnapshot{
		Source: "upstream", SyncedAt: "now", Models: map[string]service.UpstreamModelMetadata{},
	}, []string{}, true)

	require.NoError(t, err)
	require.Equal(t, map[string]any{}, got.Credentials["model_mapping"])
	require.NotNil(t, got.GetUpstreamModelMetadataSnapshot().CatalogModelIDs)
	require.Empty(t, got.GetUpstreamModelMetadataSnapshot().CatalogModelIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPersistUpstreamModelCatalogRollsBackSQLAndOutboxFailures(t *testing.T) {
	for _, failAt := range []string{"update", "outbox", "commit"} {
		t.Run(failAt, func(t *testing.T) {
			cache := &modelCatalogCacheSpy{}
			repo, mock := newModelCatalogRepo(t, cache)
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey,
				`{"api_key":"sk-test","base_url":"https://upstream.example"}`, `{}`, nil, nil)
			update := mock.ExpectQuery(`(?s)UPDATE accounts.*RETURNING updated_at`)
			if failAt == "update" {
				update.WillReturnError(errors.New("update failed"))
			} else {
				update.WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
				expectModelCatalogGroups(mock)
				outbox := mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox"))
				if failAt == "outbox" {
					outbox.WillReturnError(errors.New("outbox failed"))
				} else {
					outbox.WillReturnResult(sqlmock.NewResult(1, 1))
					mock.ExpectCommit().WillReturnError(errors.New("commit failed"))
				}
			}
			if failAt != "commit" {
				mock.ExpectRollback()
			}

			got, err := repo.PersistUpstreamModelCatalog(context.Background(), modelCatalogExpectedAccount(), modelCatalogSnapshot(), []string{"embed-current"}, true)

			require.EqualError(t, err, failAt+" failed")
			require.Nil(t, got)
			require.Zero(t, cache.writes)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestPersistUpstreamModelCatalogPublishesCacheAfterCommit(t *testing.T) {
	cache := &modelCatalogCacheSpy{}
	repo, mock := newModelCatalogRepo(t, cache)
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey,
		`{"api_key":"sk-test","base_url":"https://upstream.example"}`, `{}`, nil, nil)
	mock.ExpectQuery(`(?s)UPDATE accounts.*RETURNING updated_at`).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
	expectModelCatalogGroups(mock)
	expectModelCatalogOutbox(mock)
	mock.ExpectCommit()
	mock.ExpectQuery(`(?s)SELECT.*FROM "accounts"`).
		WillReturnRows(modelCatalogAccountRows(service.PlatformOpenAI, service.AccountTypeAPIKey,
			`{"api_key":"sk-test","base_url":"https://upstream.example","model_mapping":{"embed-current":"embed-current"}}`,
			`{"upstream_model_metadata":{"source":"upstream","models":{},"catalog_model_ids":[]}}`, nil, nil))
	expectModelCatalogGroups(mock)

	_, err := repo.PersistUpstreamModelCatalog(context.Background(), modelCatalogExpectedAccount(), modelCatalogSnapshot(), []string{"embed-current"}, true)

	require.NoError(t, err)
	require.Equal(t, 1, cache.writes)
	require.Equal(t, int64(27), cache.last.ID)
	require.NotNil(t, cache.last.GetUpstreamModelMetadataSnapshot().CatalogModelIDs)
	require.Empty(t, cache.last.GetUpstreamModelMetadataSnapshot().CatalogModelIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPersistUpstreamModelCatalogShadowKeepsCredentialsEmpty(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	expected := &service.Account{ID: 27, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}
	parentID := int64(5)
	expected.ParentAccountID = &parentID
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type, `{}`, `{}`, nil, parentID)
	expectModelCatalogParent(mock, service.PlatformOpenAI, service.AccountTypeOAuth, `{"access_token":"parent-token","chatgpt_account_id":"parent-identity"}`, nil)
	mock.ExpectQuery(`(?s)UPDATE accounts\s+SET extra = jsonb_set.*RETURNING updated_at`).
		WithArgs(int64(27), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
	expectModelCatalogGroups(mock)
	expectModelCatalogOutbox(mock)
	mock.ExpectCommit()

	ctx := service.WithUpstreamModelCatalogCredentialAccount(context.Background(), modelCatalogExpectedParent())
	got, err := repo.PersistUpstreamModelCatalog(ctx, expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

	require.NoError(t, err)
	require.Empty(t, got.Credentials)
	require.True(t, got.IsCredentialShadow())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPersistUpstreamModelCatalogShadowRejectsChangedParentIdentity(t *testing.T) {
	for _, tt := range []struct {
		name        string
		platform    string
		accountType string
		credentials string
		parentID    any
	}{
		{"access token", service.PlatformOpenAI, service.AccountTypeOAuth, `{"access_token":"changed-token","chatgpt_account_id":"parent-identity"}`, nil},
		{"account ID", service.PlatformOpenAI, service.AccountTypeOAuth, `{"access_token":"parent-token","chatgpt_account_id":"changed-identity"}`, nil},
		{"base URL", service.PlatformOpenAI, service.AccountTypeOAuth, `{"access_token":"parent-token","chatgpt_account_id":"parent-identity","base_url":"https://new.example"}`, nil},
		{"platform", service.PlatformAnthropic, service.AccountTypeOAuth, `{"access_token":"parent-token","chatgpt_account_id":"parent-identity"}`, nil},
		{"type", service.PlatformOpenAI, service.AccountTypeAPIKey, `{"access_token":"parent-token","chatgpt_account_id":"parent-identity"}`, nil},
		{"nested shadow", service.PlatformOpenAI, service.AccountTypeOAuth, `{"access_token":"parent-token","chatgpt_account_id":"parent-identity"}`, int64(9)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, mock := newModelCatalogRepo(t, nil)
			parentID := int64(5)
			expected := &service.Account{ID: 27, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &parentID}
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type, `{}`, `{}`, nil, parentID)
			expectModelCatalogParent(mock, tt.platform, tt.accountType, tt.credentials, tt.parentID)
			mock.ExpectRollback()
			ctx := service.WithUpstreamModelCatalogCredentialAccount(context.Background(), modelCatalogExpectedParent())

			got, err := repo.PersistUpstreamModelCatalog(ctx, expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

			require.ErrorIs(t, err, service.ErrUpstreamModelCatalogIdentityChanged)
			require.Nil(t, got)
			require.Empty(t, expected.Credentials)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestPersistUpstreamModelCatalogShadowRequiresCapturedMatchingParent(t *testing.T) {
	for _, parent := range []*service.Account{nil, {ID: 99, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}} {
		t.Run(map[bool]string{true: "missing parent", false: "different parent"}[parent == nil], func(t *testing.T) {
			repo, mock := newModelCatalogRepo(t, nil)
			parentID := int64(5)
			expected := &service.Account{ID: 27, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &parentID}
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, expected.Platform, expected.Type, `{}`, `{}`, nil, parentID)
			mock.ExpectRollback()
			ctx := service.WithUpstreamModelCatalogCredentialAccount(context.Background(), parent)

			got, err := repo.PersistUpstreamModelCatalog(ctx, expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

			require.ErrorIs(t, err, service.ErrUpstreamModelCatalogIdentityChanged)
			require.Nil(t, got)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestPersistUpstreamModelCatalogCallerTransactionPublishesOnlyCommittedAccount(t *testing.T) {
	cache := &modelCatalogCacheSpy{}
	repo, mock := newModelCatalogRepo(t, cache)
	mock.ExpectBegin()
	tx, err := repo.client.Tx(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey,
		`{"api_key":"sk-test","base_url":"https://upstream.example"}`, `{}`, nil, nil)
	mock.ExpectQuery(`(?s)UPDATE accounts.*RETURNING updated_at`).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
	expectModelCatalogGroups(mock)
	expectModelCatalogOutbox(mock)
	expected := modelCatalogExpectedAccount()

	fresh, err := repo.PersistUpstreamModelCatalog(dbent.NewTxContext(context.Background(), tx), expected, modelCatalogSnapshot(), []string{"embed-current"}, true)

	require.NoError(t, err)
	require.Equal(t, int64(27), fresh.ID)
	require.Zero(t, cache.writes)
	require.NoError(t, mock.ExpectationsWereMet())
	expected.ID = 999 // A deferred notification must retain the persisted ID.
	mock.ExpectCommit()
	mock.ExpectQuery(`(?s)SELECT.*FROM "accounts"`).WithArgs(int64(27)).
		WillReturnRows(modelCatalogAccountRows(service.PlatformOpenAI, service.AccountTypeAPIKey,
			`{"api_key":"sk-test","base_url":"https://upstream.example"}`, `{}`, nil, nil))
	expectModelCatalogGroups(mock)

	require.NoError(t, tx.Commit())
	require.Equal(t, 1, cache.writes)
	require.Equal(t, int64(27), cache.last.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func newModelCatalogRepo(t *testing.T, cache service.SchedulerCache) (*accountRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	return newAccountRepositoryWithSQL(client, db, cache), mock
}

func modelCatalogExpectedAccount() *service.Account {
	return &service.Account{
		ID: 27, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://upstream.example"},
	}
}

func modelCatalogSnapshot() service.UpstreamModelMetadataSnapshot {
	return service.UpstreamModelMetadataSnapshot{
		Source: "upstream", SyncedAt: "now",
		Models: map[string]service.UpstreamModelMetadata{"embed-current": {ID: "embed-current"}},
	}
}

func modelCatalogExpectedParent() *service.Account {
	return &service.Account{
		ID: 5, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "parent-token", "chatgpt_account_id": "parent-identity"},
	}
}

func expectModelCatalogParent(mock sqlmock.Sqlmock, platform, accountType, credentials string, parentID any) {
	mock.ExpectQuery(`(?s)SELECT.*FROM "accounts".*FOR SHARE`).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform", "type", "credentials", "extra", "parent_account_id"}).
			AddRow(int64(5), platform, accountType, []byte(credentials), []byte(`{}`), parentID))
}

func expectModelCatalogLockedAccount(mock sqlmock.Sqlmock, platform, accountType, credentials, extra string, proxyID, parentID any) {
	mock.ExpectQuery(`(?s)SELECT.*FROM "accounts".*FOR UPDATE`).
		WillReturnRows(modelCatalogAccountRows(platform, accountType, credentials, extra, proxyID, parentID))
}

func modelCatalogAccountRows(platform, accountType, credentials, extra string, proxyID, parentID any) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "name", "platform", "type", "credentials", "extra", "proxy_id", "parent_account_id", "status", "schedulable", "updated_at"}).
		AddRow(int64(27), "latest-name", platform, accountType, []byte(credentials), []byte(extra), proxyID, parentID, service.StatusActive, true, time.Now())
}

func expectModelCatalogGroups(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`(?s)SELECT.*FROM "account_groups"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "account_id", "group_id", "priority", "created_at"}))
}

func expectModelCatalogOutbox(mock sqlmock.Sqlmock) {
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
		WithArgs(service.SchedulerOutboxEventAccountChanged, int64(27), nil, nil, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
}

type catalogJSON string

func (want catalogJSON) Match(value driver.Value) bool {
	var got, expected any
	body, ok := value.(string)
	if !ok {
		return false
	}
	if json.Unmarshal([]byte(body), &got) != nil || json.Unmarshal([]byte(want), &expected) != nil {
		return false
	}
	gotJSON, _ := json.Marshal(got)
	expectedJSON, _ := json.Marshal(expected)
	return string(gotJSON) == string(expectedJSON)
}

type modelCatalogCacheSpy struct {
	service.SchedulerCache
	writes int
	last   *service.Account
}

func (s *modelCatalogCacheSpy) SetAccount(_ context.Context, account *service.Account) error {
	s.writes++
	s.last = account
	return nil
}
