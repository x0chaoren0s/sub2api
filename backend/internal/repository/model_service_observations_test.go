package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestModelServiceObservationsBatchReadsAccountModelAndEndpoint(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := &accountRepository{sql: db}
	at := time.Date(2026, 11, 28, 1, 2, 3, 0, time.FixedZone("UTC+8", 8*3600))
	mock.ExpectQuery(`(?s)SELECT DISTINCT ON \(account_id, model_id, endpoint\).*usage_logs ul.*ul\.account_id = ANY\(\$1\).*ul\.actual_cost > 0 OR ul\.input_tokens > 0.*ul\.upstream_endpoint = '/v1/audio/speech' AND ul\.billing_mode = 'per_request'.*ops_error_logs e.*e\.account_id = ANY\(\$1\).*NOT e\.is_count_tokens.*e\.error_phase = 'upstream'.*NOT LIKE 'Recovered upstream error%'`).
		WithArgs("{1,2}").
		WillReturnRows(sqlmock.NewRows([]string{"account_id", "model_id", "endpoint", "status", "at", "message"}).
			AddRow(1, "embed", "/v1/embeddings", "success", at, "").
			AddRow(2, "chat", "/v1/responses", "failure", at, "HTTP 429"))
	records, err := repo.ListModelServiceCallObservations(context.Background(), []int64{1, 2})
	require.NoError(t, err)
	require.Len(t, records, 2)
	require.Equal(t, int64(1), records[0].AccountID)
	require.Equal(t, "embed", records[0].ModelID)
	require.Equal(t, "2026-11-27T17:02:03Z", records[0].At)
	require.Equal(t, "success", records[0].Status)
	require.Equal(t, "/v1/embeddings", records[0].Endpoint)
	require.True(t, records[0].Historical)
	require.Equal(t, "HTTP 429", records[1].Message)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestModelServiceObservationsEmptyBatchAndQueryFailure(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := &accountRepository{sql: db}
	records, err := repo.ListModelServiceCallObservations(context.Background(), nil)
	require.NoError(t, err)
	require.Empty(t, records)
	mock.ExpectQuery(`(?s)SELECT DISTINCT ON`).WithArgs("{1}").WillReturnError(errors.New("db unavailable"))
	_, err = repo.ListModelServiceCallObservations(context.Background(), []int64{1})
	require.ErrorContains(t, err, "db unavailable")
	require.NoError(t, mock.ExpectationsWereMet())
}
