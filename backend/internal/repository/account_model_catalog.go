package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

var _ service.UpstreamModelCatalogPersister = (*accountRepository)(nil)

func (r *accountRepository) PersistUpstreamModelCatalog(
	ctx context.Context,
	expected *service.Account,
	snapshot service.UpstreamModelMetadataSnapshot,
	modelIDs []string,
	syncScheduling bool,
) (*service.Account, error) {
	if expected == nil {
		return nil, service.ErrAccountNilInput
	}
	if expected.ID <= 0 {
		return nil, service.ErrAccountNotFound
	}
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
	txCtx := dbent.NewTxContext(ctx, tx)
	scoped := *r
	scoped.client = tx.Client()
	scoped.sql = tx.Client()
	scoped.schedulerCache = nil

	fresh, err := scoped.persistUpstreamModelCatalogInTx(txCtx, expected, snapshot, modelIDs, syncScheduling)
	if err != nil {
		return nil, err
	}
	if r.schedulerCache != nil {
		accountID := fresh.ID
		tx.OnCommit(func(next dbent.Committer) dbent.Committer {
			return dbent.CommitFunc(func(commitCtx context.Context, committingTx *dbent.Tx) error {
				if err := next.Commit(commitCtx, committingTx); err != nil {
					return err
				}
				r.syncSchedulerAccountSnapshotDetached(context.Background(), accountID)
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

func (r *accountRepository) persistUpstreamModelCatalogInTx(
	ctx context.Context,
	expected *service.Account,
	snapshot service.UpstreamModelMetadataSnapshot,
	modelIDs []string,
	syncScheduling bool,
) (*service.Account, error) {
	entity, err := r.client.Account.Query().
		Where(dbaccount.IDEQ(expected.ID), dbaccount.DeletedAtIsNil()).
		ForUpdate().
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	current := accountEntityToService(entity)
	if !sameUpstreamModelCatalogIdentity(expected, current) {
		return nil, service.ErrUpstreamModelCatalogIdentityChanged
	}
	if current.IsCredentialShadow() {
		if err := r.lockAndMatchModelCatalogParent(ctx, expected); err != nil {
			return nil, err
		}
	}
	proxyMatches, err := lockAndMatchProbeProxyIdentity(ctx, r.client, expected)
	if err != nil {
		return nil, err
	}
	if !proxyMatches {
		return nil, service.ErrUpstreamModelCatalogIdentityChanged
	}

	snapshot, mapping := service.MergeUpstreamModelCatalogSnapshot(current, snapshot, modelIDs, syncScheduling)
	extraPatch, err := service.MergeUpstreamModelCatalogGrokObservation(ctx, current)
	if err != nil {
		return nil, err
	}
	snapshotJSON, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	extraExpression := `jsonb_set(COALESCE(extra, '{}'::jsonb), '{upstream_model_metadata}', $2::jsonb, true)`
	credentialsAssignment := ""
	args := []any{expected.ID, string(snapshotJSON)}
	if mapping != nil {
		mappingJSON, err := json.Marshal(mapping)
		if err != nil {
			return nil, err
		}
		credentialsAssignment = "    credentials = jsonb_set(COALESCE(credentials, '{}'::jsonb), '{model_mapping}', $3::jsonb, true),\n"
		args = append(args, string(mappingJSON))
		entity.Credentials = copyJSONMap(entity.Credentials)
		if entity.Credentials == nil {
			entity.Credentials = make(map[string]any)
		}
		rawMapping := make(map[string]any, len(mapping))
		for source, target := range mapping {
			rawMapping[source] = target
		}
		entity.Credentials["model_mapping"] = rawMapping
	}
	if extraPatch != nil {
		patchJSON, err := json.Marshal(extraPatch)
		if err != nil {
			return nil, err
		}
		args = append(args, string(patchJSON))
		extraExpression += fmt.Sprintf(" || $%d::jsonb", len(args))
	}
	query := "UPDATE accounts\nSET extra = " + extraExpression + ",\n" + credentialsAssignment + `    updated_at = NOW()
WHERE id = $1 AND deleted_at IS NULL
RETURNING updated_at`
	rows, err := r.client.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		err := rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
		return nil, service.ErrAccountNotFound
	}
	err = rows.Scan(&entity.UpdatedAt)
	closeErr := rows.Close()
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	entity.Extra = copyJSONMap(entity.Extra)
	if entity.Extra == nil {
		entity.Extra = make(map[string]any)
	}
	entity.Extra[service.UpstreamModelMetadataExtraKey] = snapshot
	for key, value := range extraPatch {
		entity.Extra[key] = value
	}
	accounts, err := r.accountsToService(ctx, []*dbent.Account{entity})
	if err != nil {
		return nil, err
	}
	fresh := &accounts[0]
	if err := enqueueSchedulerOutbox(ctx, r.client, service.SchedulerOutboxEventAccountChanged, &fresh.ID, nil, buildSchedulerGroupPayload(fresh.GroupIDs)); err != nil {
		return nil, err
	}
	return fresh, nil
}

func (r *accountRepository) lockAndMatchModelCatalogParent(ctx context.Context, expected *service.Account) error {
	parent := service.UpstreamModelCatalogCredentialAccount(ctx)
	if parent == nil || parent.ID != *expected.ParentAccountID || parent.IsCredentialShadow() || !parent.IsOpenAIOAuth() {
		return service.ErrUpstreamModelCatalogIdentityChanged
	}
	entity, err := r.client.Account.Query().
		Where(dbaccount.IDEQ(parent.ID), dbaccount.DeletedAtIsNil()).
		ForShare().
		Only(ctx)
	if dbent.IsNotFound(err) {
		return service.ErrUpstreamModelCatalogIdentityChanged
	}
	if err != nil {
		return err
	}
	current := accountEntityToService(entity)
	if current.IsCredentialShadow() || !current.IsOpenAIOAuth() || !sameUpstreamModelCatalogCredentialIdentity(parent, current) {
		return service.ErrUpstreamModelCatalogIdentityChanged
	}
	return nil
}

func sameUpstreamModelCatalogIdentity(expected, current *service.Account) bool {
	if !sameCatalogAccountID(expected.ProxyID, current.ProxyID) ||
		!sameCatalogAccountID(expected.ParentAccountID, current.ParentAccountID) {
		return false
	}
	return sameUpstreamModelCatalogCredentialIdentity(expected, current)
}

func sameUpstreamModelCatalogCredentialIdentity(expected, current *service.Account) bool {
	if expected.Platform != current.Platform || expected.Type != current.Type {
		return false
	}
	identityKeys := []string{
		"api_key", "base_url", "access_token", "refresh_token", "id_token",
		"project_id", "service_account_json", "service_account", "api_protocol", "account_mode", "auth_mode", "openai_auth_mode", "media_provider",
	}
	if expected.IsOpenAIAgentIdentity() {
		identityKeys = append(identityKeys, "agent_private_key", "agent_runtime_id", "task_id")
	}
	if expected.IsGrokOAuth() {
		identityKeys = append(identityKeys, "sub", "email")
	}
	if expected.Platform == service.PlatformAntigravity && expected.Type != service.AccountTypeAPIKey {
		identityKeys = append(identityKeys, "plan_type")
	}
	for _, key := range identityKeys {
		if expected.GetCredential(key) != current.GetCredential(key) {
			return false
		}
	}
	if expected.IsVertexServiceAccount() {
		if expected.VertexLocation("") != current.VertexLocation("") {
			return false
		}
		// Vertex accepts either a JSON string or a nested JSON object; the
		// string credential getter cannot compare the latter's key material.
		for _, key := range []string{"service_account_json", "service_account"} {
			if !reflect.DeepEqual(expected.Credentials[key], current.Credentials[key]) {
				return false
			}
		}
	}
	if expected.GetOpenAIFormatBaseURL() != current.GetOpenAIFormatBaseURL() ||
		expected.GetChatGPTAccountID() != current.GetChatGPTAccountID() ||
		expected.IsChatGPTAccountFedRAMP() != current.IsChatGPTAccountFedRAMP() ||
		expected.GetAnthropicAPIKeyAuthScheme() != current.GetAnthropicAPIKeyAuthScheme() {
		return false
	}
	return true
}

func sameCatalogAccountID(expected, current *int64) bool {
	if expected == nil || current == nil {
		return expected == nil && current == nil
	}
	return *expected == *current
}
