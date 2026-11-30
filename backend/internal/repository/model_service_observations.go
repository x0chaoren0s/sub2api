package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// Latest calls are selected per account, actual upstream model and endpoint in
// one read. Positive usage distinguishes success from failed-request zero usage
// placeholders. Validated audio also counts when both price and tokens are zero.
const listModelServiceCallObservationsSQL = `
SELECT DISTINCT ON (account_id, model_id, endpoint)
  account_id, model_id, endpoint, status, at, message
FROM (
  SELECT ul.account_id,
    COALESCE(NULLIF(BTRIM(ul.upstream_model), ''), ul.model) AS model_id,
    COALESCE(NULLIF(BTRIM(ul.upstream_endpoint), ''), NULLIF(BTRIM(ul.inbound_endpoint), '')) AS endpoint,
    'success'::text AS status, ul.created_at AS at, ''::text AS message, ul.id
  FROM usage_logs ul
  WHERE ul.account_id = ANY($1)
    AND (ul.actual_cost > 0 OR ul.input_tokens > 0 OR ul.output_tokens > 0
      OR ul.cache_creation_tokens > 0 OR ul.cache_read_tokens > 0
      OR ul.image_count > 0 OR ul.video_count > 0
      OR (ul.upstream_endpoint = '/v1/audio/speech' AND ul.billing_mode = 'per_request'))
  UNION ALL
  SELECT e.account_id,
    COALESCE(NULLIF(BTRIM(e.upstream_model), ''), e.model, '') AS model_id,
    COALESCE(NULLIF(BTRIM(e.upstream_endpoint), ''), NULLIF(BTRIM(e.inbound_endpoint), '')) AS endpoint,
    'failure'::text AS status, e.created_at AS at,
    CASE WHEN e.upstream_status_code BETWEEN 400 AND 599 THEN 'HTTP ' || e.upstream_status_code::text
      WHEN e.status_code BETWEEN 400 AND 599 THEN 'HTTP ' || e.status_code::text
      ELSE 'Upstream call failed' END AS message, e.id
  FROM ops_error_logs e
  WHERE e.account_id = ANY($1)
    AND NOT e.is_count_tokens
    AND (e.error_phase = 'upstream' OR e.error_source IN ('upstream_http', 'upstream_stream'))
    AND COALESCE(e.error_message, '') NOT LIKE 'Recovered upstream error%'
    AND COALESCE(e.error_message, '') NOT LIKE 'Recovered account authentication failure%'
) calls
WHERE endpoint IS NOT NULL
ORDER BY account_id, model_id, endpoint, at DESC, status ASC, id DESC`

var _ service.ModelServiceCallObservationReader = (*accountRepository)(nil)

func (r *accountRepository) ListModelServiceCallObservations(ctx context.Context, accountIDs []int64) ([]service.ModelServiceCallRecord, error) {
	result := make([]service.ModelServiceCallRecord, 0)
	if len(accountIDs) == 0 {
		return result, nil
	}
	if r == nil || r.sql == nil {
		return nil, fmt.Errorf("model service observations repository unavailable")
	}
	rows, err := r.sql.QueryContext(ctx, listModelServiceCallObservationsSQL, pq.Array(accountIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var record service.ModelServiceCallRecord
		var at time.Time
		if err := rows.Scan(&record.AccountID, &record.ModelID, &record.Endpoint, &record.Status, &at, &record.Message); err != nil {
			return nil, err
		}
		record.At = at.UTC().Format(time.RFC3339Nano)
		record.Historical = true
		result = append(result, record)
	}
	return result, rows.Err()
}
