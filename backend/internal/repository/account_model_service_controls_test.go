package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

const modelStateTestExtra = `{"unrelated":{"keep":true},"model_service_disabled_models":{"other":true},"upstream_model_metadata":{"catalog_model_ids":["embed-current","chat"],"models":{"embed-current":{"id":"embed-current","service_kinds":["embeddings"]},"chat":{"id":"chat"}}}}`

func TestSetAccountModelServiceEnabledPreservesLatestAliasesAndOtherState(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{true: "enable", false: "hide"}[enabled], func(t *testing.T) {
			repo, mock := newModelCatalogRepo(t, nil)
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey, `{"api_key":"keep-secret","model_mapping":{"latest-alias":"chat","chat":"chat"}}`, modelStateTestExtra, nil, nil)
			expectModelCatalogGroups(mock)
			update := mock.ExpectQuery(`(?s)UPDATE accounts SET extra.*RETURNING updated_at`)
			if enabled {
				update.WithArgs(int64(27), catalogJSON(`{"model_service_disabled_models":{"other":true}}`), catalogJSON(`{"latest-alias":"chat","chat":"chat","embed-current":"embed-current"}`))
			} else {
				update.WithArgs(int64(27), catalogJSON(`{"model_service_disabled_models":{"other":true,"embed-current":true}}`))
			}
			update.WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
			expectModelCatalogOutbox(mock)
			mock.ExpectCommit()
			account, err := repo.SetAccountModelServiceEnabled(context.Background(), 27, "embed-current", enabled)
			require.NoError(t, err)
			require.Equal(t, !enabled, service.IsModelServiceModelHidden(account, "embed-current"))
			require.True(t, service.IsModelServiceModelHidden(account, "other"))
			require.Equal(t, "chat", account.GetMappedModel("latest-alias"))
			require.Equal(t, "keep-secret", account.GetCredential("api_key"))
			require.Equal(t, map[string]any{"keep": true}, account.Extra["unrelated"])
			require.Equal(t, enabled, account.IsModelSupported("embed-current"))
			require.True(t, account.Schedulable)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSetAccountModelServiceEnabledRollsBackWithoutPublishing(t *testing.T) {
	for _, failAt := range []string{"update", "outbox", "commit"} {
		t.Run(failAt, func(t *testing.T) {
			cache := &modelCatalogCacheSpy{}
			repo, mock := newModelCatalogRepo(t, cache)
			mock.ExpectBegin()
			expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey, `{"model_mapping":{"embed-current":"embed-current"}}`, modelStateTestExtra, nil, nil)
			expectModelCatalogGroups(mock)
			update := mock.ExpectQuery(`(?s)UPDATE accounts SET extra.*RETURNING updated_at`).WithArgs(int64(27), sqlmock.AnyArg())
			if failAt == "update" {
				update.WillReturnError(errors.New("update failed"))
			} else {
				update.WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
				outbox := mock.ExpectExec(`INSERT INTO scheduler_outbox`)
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
			result, err := repo.SetAccountModelServiceEnabled(context.Background(), 27, "embed-current", false)
			require.EqualError(t, err, failAt+" failed")
			require.Nil(t, result)
			require.Zero(t, cache.writes)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSetAccountModelServiceEnabledRejectsMissingCatalogModel(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey, `{"model_mapping":{"retired":"retired"}}`, `{"upstream_model_metadata":{"catalog_model_ids":[],"models":{}}}`, nil, nil)
	expectModelCatalogGroups(mock)
	mock.ExpectRollback()
	result, err := repo.SetAccountModelServiceEnabled(context.Background(), 27, "retired", true)
	require.Error(t, err)
	require.Nil(t, result)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountListCanSearchExactID(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	mock.ExpectQuery(`(?s)SELECT.*FROM "accounts".* OR .*`).WithArgs(sqlmock.AnyArg(), int64(91)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	result, err := repo.ListAllWithFilters(context.Background(), "", "", "", "91", 0, "")
	require.NoError(t, err)
	require.Empty(t, result)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSetAccountModelServiceEnabledPublishesSchedulerSnapshotAfterCommit(t *testing.T) {
	cache := &modelCatalogCacheSpy{}
	repo, mock := newModelCatalogRepo(t, cache)
	mock.ExpectBegin()
	expectModelCatalogLockedAccount(mock, service.PlatformOpenAI, service.AccountTypeAPIKey, `{"model_mapping":{"embed-current":"embed-current"}}`, modelStateTestExtra, nil, nil)
	expectModelCatalogGroups(mock)
	mock.ExpectQuery(`(?s)UPDATE accounts SET extra.*RETURNING updated_at`).WithArgs(int64(27), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(time.Now()))
	expectModelCatalogOutbox(mock)
	mock.ExpectCommit()
	mock.ExpectQuery(`(?s)SELECT.*FROM "accounts"`).WithArgs(int64(27)).WillReturnRows(modelCatalogAccountRows(service.PlatformOpenAI, service.AccountTypeAPIKey, `{"model_mapping":{"embed-current":"embed-current"}}`, `{"model_service_disabled_models":{"embed-current":true}}`, nil, nil))
	expectModelCatalogGroups(mock)
	result, err := repo.SetAccountModelServiceEnabled(context.Background(), 27, "embed-current", false)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, cache.writes)
	require.False(t, cache.last.IsModelSupported("embed-current"))
	require.NoError(t, mock.ExpectationsWereMet())
}
