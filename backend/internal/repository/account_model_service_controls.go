package repository

import (
	"context"
	"encoding/json"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

var _ service.AccountModelServiceStatePersister = (*accountRepository)(nil)

func (r *accountRepository) SetAccountModelServiceEnabled(ctx context.Context, id int64, model string, enabled bool) (*service.Account, error) {
	tx := dbent.TxFromContext(ctx)
	ownsTx := tx == nil
	if ownsTx {
		var err error
		tx, err = r.client.Tx(ctx)
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback() }()
	}
	ctx = dbent.NewTxContext(ctx, tx)
	scoped := *r
	scoped.client, scoped.sql, scoped.schedulerCache = tx.Client(), tx.Client(), nil
	entity, err := scoped.client.Account.Query().Where(dbaccount.IDEQ(id), dbaccount.DeletedAtIsNil()).ForUpdate().Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	accounts, err := scoped.accountsToService(ctx, []*dbent.Account{entity})
	if err != nil {
		return nil, err
	}
	fresh := &accounts[0]
	patch, mapping, err := service.PrepareAccountModelServiceState(ctx, fresh, model, enabled)
	if err != nil {
		return nil, err
	}
	extraJSON, err := json.Marshal(patch)
	if err != nil {
		return nil, err
	}
	args := []any{id, string(extraJSON)}
	query := "UPDATE accounts SET extra = COALESCE(extra, '{}'::jsonb) || $2::jsonb"
	if mapping != nil {
		mappingJSON, err := json.Marshal(mapping)
		if err != nil {
			return nil, err
		}
		query += ", credentials = jsonb_set(COALESCE(credentials, '{}'::jsonb), '{model_mapping}', $3::jsonb, true)"
		args = append(args, string(mappingJSON))
		fresh.Credentials = copyJSONMap(fresh.Credentials)
		rawMapping := make(map[string]any, len(mapping))
		for source, target := range mapping {
			rawMapping[source] = target
		}
		fresh.Credentials["model_mapping"] = rawMapping
	}
	query += ", updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL RETURNING updated_at"
	rows, err := scoped.client.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		readErr := rows.Err()
		_ = rows.Close()
		if readErr != nil {
			return nil, readErr
		}
		return nil, service.ErrAccountNotFound
	}
	scanErr := rows.Scan(&fresh.UpdatedAt)
	readErr := rows.Err()
	closeErr := rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	fresh.Extra = copyJSONMap(fresh.Extra)
	if fresh.Extra == nil {
		fresh.Extra = make(map[string]any)
	}
	for key, value := range patch {
		fresh.Extra[key] = value
	}
	if err := enqueueSchedulerOutbox(ctx, scoped.client, service.SchedulerOutboxEventAccountChanged, &fresh.ID, nil, buildSchedulerGroupPayload(fresh.GroupIDs)); err != nil {
		return nil, err
	}
	if r.schedulerCache != nil {
		tx.OnCommit(func(next dbent.Committer) dbent.Committer {
			return dbent.CommitFunc(func(commitCtx context.Context, committingTx *dbent.Tx) error {
				if err := next.Commit(commitCtx, committingTx); err != nil {
					return err
				}
				r.syncSchedulerAccountSnapshotDetached(context.Background(), id)
				return nil
			})
		})
	}
	if ownsTx {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}
	return fresh, nil
}
