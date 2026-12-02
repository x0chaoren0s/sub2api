package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type compositeAvailabilityGroupRepo struct{ GroupRepository }

func (compositeAvailabilityGroupRepo) GetByIDLite(context.Context, int64) (*Group, error) {
	return &Group{ID: 7, Platform: PlatformComposite}, nil
}

type compositeAvailabilityAccountRepo struct {
	AccountRepository
	accounts []Account
	err      error
	calls    int
	groupID  int64
}

func (r *compositeAvailabilityAccountRepo) ListSchedulableByGroupID(_ context.Context, groupID int64) ([]Account, error) {
	r.calls++
	r.groupID = groupID
	return r.accounts, r.err
}

type compositeAvailabilityRouteRepo struct {
	CompositeModelRouteRepository
	routes []CompositeModelRoute
}

func (r *compositeAvailabilityRouteRepo) ListByGroup(context.Context, int64, bool) ([]CompositeModelRoute, error) {
	return r.routes, nil
}

func compositeAvailabilityAccount() Account {
	return Account{
		ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{
			"current": "current", "retired": "retired", "route-alias": "current",
		}},
		Extra: map[string]any{UpstreamModelMetadataExtraKey: map[string]any{
			"catalog_model_ids": []string{"current"},
			"models": map[string]any{"current": map[string]any{
				"id": "current", "service_kinds": []string{"embeddings"},
				"supported_endpoints": []string{"/v1/embeddings"}, "declared_endpoints": []string{"/v1/embeddings"},
			}},
		}},
	}
}

func compositeAvailabilityRead(t *testing.T, accounts *compositeAvailabilityAccountRepo, routes []CompositeModelRoute) ([]map[string]any, *compositeAvailabilityRouteRepo) {
	t.Helper()
	repo := &compositeAvailabilityRouteRepo{routes: routes}
	svc := &adminServiceImpl{groupRepo: compositeAvailabilityGroupRepo{}, compositeRouteRepo: repo}
	if accounts != nil {
		svc.accountRepo = accounts
	}
	result, err := svc.ListCompositeRoutes(context.Background(), 7)
	require.NoError(t, err)
	body, err := json.Marshal(result)
	require.NoError(t, err)
	var data []map[string]any
	require.NoError(t, json.Unmarshal(body, &data))
	return data, repo
}

func TestCompositeRouteAvailabilityMarksRetiredTargetsAndPreservesDefinitions(t *testing.T) {
	accountRepo := &compositeAvailabilityAccountRepo{accounts: []Account{compositeAvailabilityAccount()}}
	definitions := []CompositeModelRoute{
		{ID: 1, GroupID: 7, PublicModel: "business-current", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true},
		{ID: 2, GroupID: 7, PublicModel: "business-retired", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "retired", Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true},
		{ID: 3, GroupID: 7, PublicModel: "disabled", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: CompositeRouteEndpointEmbeddings},
		{ID: 4, GroupID: 7, PublicModel: "dynamic/", MatchType: CompositeRouteMatchPrefix, TargetPlatform: PlatformOpenAI, Endpoint: CompositeRouteEndpointAny, Enabled: true},
		{ID: 5, GroupID: 7, PublicModel: "current", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true},
		{ID: 6, GroupID: 7, PublicModel: "fixed/", MatchType: CompositeRouteMatchPrefix, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true},
		{ID: 7, GroupID: 7, PublicModel: "mapped", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "route-alias", Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true},
		{ID: 8, GroupID: 7, PublicModel: "wrong-endpoint", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: CompositeRouteEndpointChatCompletions, Enabled: true},
		{ID: 9, GroupID: 7, PublicModel: "any-declared", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: CompositeRouteEndpointAny, Enabled: true},
		{ID: 10, GroupID: 7, PublicModel: "wrong-provider", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformAnthropic, UpstreamModel: "current", Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true},
	}
	before, err := json.Marshal(definitions)
	require.NoError(t, err)
	data, repo := compositeAvailabilityRead(t, accountRepo, definitions)
	require.Len(t, data, 10, "retired business definitions stay visible")
	for i, want := range []struct{ availability, reason string }{
		{"available", ""}, {"unavailable", "target_not_available"}, {"unavailable", "disabled"},
		{"undeclared", "dynamic_target"}, {"available", ""}, {"available", ""}, {"available", ""},
		{"unavailable", "endpoint_not_integrated"}, {"available", ""}, {"unavailable", "target_not_available"},
	} {
		require.Equal(t, want.availability, data[i]["availability"], "route=%v", data[i]["public_model"])
		if want.reason != "" {
			require.Equal(t, want.reason, data[i]["blocking_reason"])
		} else {
			require.Empty(t, data[i]["blocking_reason"])
		}
	}
	require.Equal(t, 1, accountRepo.calls, "all route definitions share one account read")
	require.Equal(t, int64(7), accountRepo.groupID)
	after, err := json.Marshal(repo.routes)
	require.NoError(t, err)
	require.JSONEq(t, string(before), string(after), "computed markers must not mutate stored route definitions")
}

func TestCompositeRouteAvailabilityDoesNotVerifyUnknownCatalogsOrReadFailures(t *testing.T) {
	route := CompositeModelRoute{ID: 1, PublicModel: "business", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true}
	for _, tc := range []struct {
		name string
		repo *compositeAvailabilityAccountRepo
	}{
		{"missing repository", nil},
		{"read failure", &compositeAvailabilityAccountRepo{err: errors.New("DATABASE_SECRET")}},
		{"unknown catalog", &compositeAvailabilityAccountRepo{accounts: []Account{{
			ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, _ := compositeAvailabilityRead(t, tc.repo, []CompositeModelRoute{route})
			require.Equal(t, "undeclared", data[0]["availability"])
			require.NotEmpty(t, data[0]["blocking_reason"])
			body, err := json.Marshal(data)
			require.NoError(t, err)
			require.NotContains(t, string(body), "DATABASE_SECRET")
		})
	}
}

func TestCompositeRouteAvailabilityDistinguishesEmptyCatalogFromUndeclaredEndpoints(t *testing.T) {
	route := CompositeModelRoute{ID: 1, PublicModel: "business", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true}
	for _, tc := range []struct {
		name         string
		extra        map[string]any
		availability string
		reason       string
	}{
		{"authoritative empty", map[string]any{"catalog_model_ids": []string{}, "models": map[string]any{}}, "unavailable", "target_not_available"},
		{"ID only", map[string]any{"catalog_model_ids": []string{"current"}, "models": map[string]any{}}, "undeclared", "endpoint_undeclared"},
		{"explicit unsupported", map[string]any{"catalog_model_ids": []string{"current"}, "models": map[string]any{"current": map[string]any{"id": "current", "supported_endpoints": []string{}}}}, "unavailable", "endpoint_not_integrated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := compositeAvailabilityAccount()
			account.Extra[UpstreamModelMetadataExtraKey] = tc.extra
			data, _ := compositeAvailabilityRead(t, &compositeAvailabilityAccountRepo{accounts: []Account{account}}, []CompositeModelRoute{route})
			require.Equal(t, tc.availability, data[0]["availability"])
			require.Equal(t, tc.reason, data[0]["blocking_reason"])
		})
	}
}

func TestCompositeRouteAvailabilityRespectsAccountWhitelistAndEndpointPermissions(t *testing.T) {
	route := CompositeModelRoute{ID: 1, PublicModel: "business", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true}
	for _, tc := range []struct {
		name   string
		change func(*Account)
		reason string
	}{
		{"whitelist denied", func(a *Account) { a.Credentials["model_mapping"] = map[string]any{"other": "other"} }, "target_not_available"},
		{"account endpoint denied", func(a *Account) {
			a.Credentials[openAIEndpointCapabilitiesCredentialKey] = []string{"chat_completions"}
		}, "endpoint_not_integrated"},
		{"unschedulable", func(a *Account) { a.Schedulable = false }, "target_not_available"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := compositeAvailabilityAccount()
			tc.change(&account)
			data, _ := compositeAvailabilityRead(t, &compositeAvailabilityAccountRepo{accounts: []Account{account}}, []CompositeModelRoute{route})
			require.Equal(t, "unavailable", data[0]["availability"])
			require.Equal(t, tc.reason, data[0]["blocking_reason"])
		})
	}
}

func TestCompositeRouteAvailabilityCombinesAccountEvidenceConservatively(t *testing.T) {
	route := CompositeModelRoute{ID: 1, PublicModel: "business", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: CompositeRouteEndpointEmbeddings, Enabled: true}
	available := compositeAvailabilityAccount()
	unknown := compositeAvailabilityAccount()
	unknown.Extra = nil
	blocked := compositeAvailabilityAccount()
	blocked.Credentials[openAIEndpointCapabilitiesCredentialKey] = []string{"chat_completions"}
	metadataOnly := compositeAvailabilityAccount()
	metadataSnapshot, ok := metadataOnly.Extra[UpstreamModelMetadataExtraKey].(map[string]any)
	require.True(t, ok)
	delete(metadataSnapshot, "catalog_model_ids")
	for _, tc := range []struct {
		name         string
		accounts     []Account
		availability string
	}{
		{"available outweighs unknown", []Account{unknown, available}, "available"},
		{"unknown prevents definitive rejection", []Account{blocked, unknown}, "undeclared"},
		{"all accounts reject endpoint", []Account{blocked, blocked}, "unavailable"},
		{"metadata confirms target without ID list", []Account{metadataOnly}, "available"},
		{"no schedulable accounts", nil, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, _ := compositeAvailabilityRead(t, &compositeAvailabilityAccountRepo{accounts: tc.accounts}, []CompositeModelRoute{route})
			require.Equal(t, tc.availability, data[0]["availability"])
		})
	}
}

func TestCompositeRouteAvailabilityRequiresEndpointEvidenceAndIntegration(t *testing.T) {
	for _, tc := range []struct {
		name         string
		endpoint     string
		metadata     map[string]any
		extra        map[string]any
		availability string
		reason       string
	}{
		{"model name is not endpoint evidence", CompositeRouteEndpointChatCompletions, map[string]any{"id": "current"}, nil, "undeclared", "endpoint_undeclared"},
		{"any requires declared endpoint", CompositeRouteEndpointAny, map[string]any{"id": "current", "service_kinds": []string{"embeddings"}}, nil, "undeclared", "endpoint_undeclared"},
		{"unsupported declared purpose", CompositeRouteEndpointAny, map[string]any{"id": "current", "declared_endpoints": []string{"/v1/rerank"}}, nil, "unavailable", "endpoint_not_integrated"},
		{"responses account permission", CompositeRouteEndpointResponses, map[string]any{"id": "current", "supported_endpoints": []string{"/v1/responses"}}, map[string]any{"openai_responses_supported": false}, "unavailable", "endpoint_not_integrated"},
		{"unclassified route endpoint", CompositeRouteEndpointCountTokens, map[string]any{"id": "current", "supported_endpoints": []string{"/v1/messages"}}, nil, "undeclared", "endpoint_undeclared"},
		{"images generation is concrete", CompositeRouteEndpointImages, map[string]any{"id": "current", "supported_endpoints": []string{"/v1/images/generations"}}, nil, "available", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := compositeAvailabilityAccount()
			metadataSnapshot, ok := account.Extra[UpstreamModelMetadataExtraKey].(map[string]any)
			require.True(t, ok)
			metadataSnapshot["models"] = map[string]any{"current": tc.metadata}
			for key, value := range tc.extra {
				account.Extra[key] = value
			}
			route := CompositeModelRoute{ID: 1, PublicModel: "business", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, UpstreamModel: "current", Endpoint: tc.endpoint, Enabled: true}
			data, _ := compositeAvailabilityRead(t, &compositeAvailabilityAccountRepo{accounts: []Account{account}}, []CompositeModelRoute{route})
			require.Equal(t, tc.availability, data[0]["availability"])
			if tc.reason != "" {
				require.Equal(t, tc.reason, data[0]["blocking_reason"])
			} else {
				require.Empty(t, data[0]["blocking_reason"])
			}
		})
	}
}
