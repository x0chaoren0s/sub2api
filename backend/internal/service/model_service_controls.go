package service

import (
	"context"
	"net/http"
	"strings"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const ModelServiceDisabledModelsExtraKey = "model_service_disabled_models"

type AccountModelServiceStatePersister interface {
	SetAccountModelServiceEnabled(context.Context, int64, string, bool) (*Account, error)
}

func modelServiceDisabledModels(account *Account) map[string]any {
	result := make(map[string]any)
	if account == nil {
		return result
	}
	switch values := account.Extra[ModelServiceDisabledModelsExtraKey].(type) {
	case map[string]any:
		for key, value := range values {
			if value == true {
				result[key] = true
			}
		}
	case map[string]bool:
		for key, value := range values {
			if value {
				result[key] = true
			}
		}
	}
	return result
}

// Check both the public name and its effective target so aliases cannot bypass
// a disabled upstream model. Passthrough accounts retain their request names.
func IsModelServiceModelHidden(account *Account, model string) bool {
	if account == nil || strings.TrimSpace(model) == "" {
		return false
	}
	switch values := account.Extra[ModelServiceDisabledModelsExtraKey].(type) {
	case map[string]any:
		if len(values) == 0 {
			return false
		}
	case map[string]bool:
		if len(values) == 0 {
			return false
		}
	default:
		return false
	}
	isDisabled := func(key string) bool {
		switch values := account.Extra[ModelServiceDisabledModelsExtraKey].(type) {
		case map[string]any:
			return values[key] == true
		case map[string]bool:
			return values[key]
		default:
			return false
		}
	}
	target := accountModelServiceTarget(account, model)
	for _, value := range []string{model, target} {
		if isDisabled(strings.TrimSpace(value)) || isDisabled(normalizeRequestedModelForLookup(account.Platform, value)) {
			return true
		}
	}
	return false
}

// Called with the latest account under the repository's row lock. Discovery
// remains separate from policy, and explicit enables never reopen empty catalogs.
func PrepareAccountModelServiceState(ctx context.Context, account *Account, model string, enabled bool) (map[string]any, map[string]string, error) {
	model = strings.TrimSpace(model)
	if account == nil {
		return nil, nil, ErrAccountNotFound
	}
	if model == "" || len(model) > 512 || strings.Contains(model, "*") || strings.IndexFunc(model, unicode.IsControl) >= 0 {
		return nil, nil, infraerrors.New(http.StatusBadRequest, "INVALID_MODEL_ID", "请选择有效的模型 ID")
	}
	if principal := adminaccess.RestrictedFromContext(ctx); principal != nil && !principal.Policy.AllowsAccount("accounts.models.write", adminaccess.Account{ID: account.ID, GroupIDs: account.GroupIDs, Type: account.Type, Platform: account.Platform}) {
		return nil, nil, infraerrors.New(http.StatusForbidden, "MODEL_STATE_FORBIDDEN", "无权修改此账号的模型")
	}
	target := accountModelServiceTarget(account, model)
	_, mappedAlias := account.ResolveMappedModel(model)
	if account.IsOpenAIPassthroughEnabled() {
		mappedAlias = false
	}
	known := false
	for _, row := range AccountModelServiceRows(account) {
		if row.ModelID == model || (mappedAlias && row.ModelID == target) {
			known = true
			break
		}
	}
	if !known {
		return nil, nil, infraerrors.New(http.StatusNotFound, "MODEL_NOT_IN_CATALOG", "模型不在此账号的当前目录中，请先同步模型")
	}
	if strings.TrimSpace(target) == "" {
		target = model
	}
	disabled := modelServiceDisabledModels(account)
	if enabled {
		delete(disabled, target)
		delete(disabled, model)
	} else {
		disabled[target] = true
	}
	var mapping map[string]string
	current := account.GetModelMapping()
	if enabled && len(current) > 0 && !mappingSupportsRequestedModel(current, model) && !mappingSupportsRequestedModel(current, normalizeRequestedModelForLookup(account.Platform, model)) {
		mapping = make(map[string]string, len(current)+1)
		for source, value := range current {
			mapping[source] = value
		}
		mapping[model] = target
	}
	return map[string]any{ModelServiceDisabledModelsExtraKey: disabled}, mapping, nil
}

func (s *adminServiceImpl) SetAccountModelServiceEnabled(ctx context.Context, id int64, model string, enabled bool) (*Account, error) {
	persister, ok := s.accountRepo.(AccountModelServiceStatePersister)
	if !ok {
		return nil, infraerrors.New(http.StatusServiceUnavailable, "MODEL_STATE_UNAVAILABLE", "模型状态保存暂不可用")
	}
	account, err := persister.SetAccountModelServiceEnabled(ctx, id, model, enabled)
	if err != nil {
		return nil, err
	}
	invalidateUpstreamModelProtocolCatalog(account)
	return account, nil
}

// Apply explicit account denials after listing fallbacks and group allowlists,
// retaining a model when another eligible source can still serve it.
func (s *GatewayService) FilterHiddenModelServiceIDs(ctx context.Context, group *Group, platform string, models []string) ([]string, error) {
	if s == nil || s.accountRepo == nil || group == nil {
		return models, nil
	}
	if strings.TrimSpace(platform) == "" {
		platform = group.Platform
	}
	accounts, err := s.accountRepo.ListSchedulableByGroupID(ctx, group.ID)
	if err != nil {
		return nil, err
	}
	var routes []CompositeModelRoute
	if platform == PlatformComposite && s.compositeResolver != nil && s.compositeResolver.repo != nil {
		// Route lookup failure keeps the account-derived catalog. A missing
		// route table is not evidence that mapped models are unavailable.
		listed, listErr := s.compositeResolver.repo.ListByGroup(ctx, group.ID, false)
		if listErr == nil {
			routes = listed
		}
	}
	filtered := make([]string, 0, len(models))
	for _, model := range models {
		blocked, allowed := false, false
		type modelTarget struct{ platform, model string }
		targets := []modelTarget{{platform, model}}
		if platform == PlatformComposite {
			targets = nil
			for _, endpoint := range []string{"", CompositeRouteEndpointResponses, CompositeRouteEndpointMessages, CompositeRouteEndpointChatCompletions, CompositeRouteEndpointGemini, CompositeRouteEndpointEmbeddings, CompositeRouteEndpointImages} {
				if route, matched := matchCompositeRoute(routes, model, endpoint); matched {
					target := strings.TrimSpace(route.UpstreamModel)
					if target == "" {
						target = model
					}
					targets = append(targets, modelTarget{route.TargetPlatform, target})
				}
			}
			if len(targets) == 0 {
				if targetPlatform, targetModel, resolved := resolveCodexCompositeModelTarget(model, accounts, nil, true); resolved {
					targets = append(targets, modelTarget{targetPlatform, targetModel})
				}
			}
		}
		for _, target := range targets {
			for i := range accounts {
				account := &accounts[i]
				if target.platform != PlatformComposite && account.Platform != target.platform && !mixedListingAccountAllowed(target.platform, account) {
					continue
				}
				if IsModelServiceModelHidden(account, target.model) {
					blocked = true
				} else if account.IsModelSupported(target.model) {
					allowed = true
				}
			}
		}
		if !blocked || allowed {
			filtered = append(filtered, model)
		}
	}
	return filtered, nil
}
