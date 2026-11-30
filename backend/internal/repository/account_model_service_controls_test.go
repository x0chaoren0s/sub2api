package repository

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

const modelStateTestExtra = `{"unrelated":{"keep":true},"model_service_disabled_models":{"other":true},"upstream_model_metadata":{"catalog_model_ids":["embed-current","chat"],"models":{"embed-current":{"id":"embed-current","service_kinds":["embeddings"]},"chat":{"id":"chat"}}}}`

func TestAccountListCanSearchExactID(t *testing.T) {
	repo, mock := newModelCatalogRepo(t, nil)
	mock.ExpectQuery(`(?s)SELECT.*FROM "accounts".* OR .*`).WithArgs(sqlmock.AnyArg(), int64(91)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	result, err := repo.ListAllWithFilters(context.Background(), "", "", "", "91", 0, "")
	require.NoError(t, err)
	require.Empty(t, result)
	require.NoError(t, mock.ExpectationsWereMet())
}
