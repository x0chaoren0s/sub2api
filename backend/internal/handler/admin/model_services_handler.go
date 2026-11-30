package admin

import (
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

var modelServiceListKinds = []string{
	"chat", "embeddings", "rerank", "images", "videos", "tts", "stt", "audio",
	"decisions", "extractions", "search", "fetch", "systemone", "unknown",
}

// ListModelServices reads persisted model snapshots; discovery and probing remain
// explicit account operations.
func (h *AccountHandler) ListModelServices(c *gin.Context) {
	kind := strings.TrimSpace(c.Query("service_kind"))
	status := strings.TrimSpace(c.Query("status"))
	search := strings.ToLower(strings.TrimSpace(c.Query("search")))
	includeHidden, hiddenErr := strconv.ParseBool(c.DefaultQuery("include_hidden", "false"))
	if hiddenErr != nil {
		response.BadRequest(c, "隐藏模型筛选无效")
		return
	}
	if (kind != "" && !slices.Contains(modelServiceListKinds, kind)) ||
		(status != "" && status != "integrated" && status != "discovered_only") || len(search) > 512 {
		response.BadRequest(c, "模型服务筛选无效")
		return
	}
	parseID := func(name string) (int64, bool) {
		raw, exists := c.GetQuery(name)
		if !exists {
			return 0, true
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		return id, err == nil && id > 0
	}
	accountID, ok := parseID("account_id")
	if !ok {
		response.BadRequest(c, "账户筛选无效")
		return
	}
	groupID, ok := parseID("group_id")
	if !ok {
		response.BadRequest(c, "分组筛选无效")
		return
	}
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 {
		response.BadRequest(c, "页码无效")
		return
	}
	pageSize, err := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	if err != nil || pageSize < 1 || pageSize > 200 {
		response.BadRequest(c, "每页数量必须介于 1 和 200")
		return
	}

	accounts, err := h.adminService.ListAccountsForSchedulerScoreFilter(c.Request.Context(), "", "", "", "", 0, "")
	if err != nil {
		response.Error(c, http.StatusServiceUnavailable, "模型服务查询失败")
		return
	}
	principal := adminaccess.RestrictedFromContext(c.Request.Context())
	rows := make([]service.ModelServiceRow, 0)
	counts := make(map[string]int, len(modelServiceListKinds))
	for _, serviceKind := range modelServiceListKinds {
		counts[serviceKind] = 0
	}
	purposeStatus := func(row service.ModelServiceRow, serviceKind string) (string, string) {
		if state, exists := row.ServiceStatuses[serviceKind]; exists {
			return state.IntegrationStatus, state.BlockingReason
		}
		return row.IntegrationStatus, row.BlockingReason
	}
	for i := range accounts {
		account := &accounts[i]
		resource := adminaccess.Account{ID: account.ID, GroupIDs: account.GroupIDs, Type: account.Type, Platform: account.Platform}
		if principal != nil && !principal.Policy.AllowsAccount("accounts.read", resource) {
			continue
		}
		if accountID > 0 && account.ID != accountID {
			continue
		}
		if groupID > 0 && (!slices.Contains(account.GroupIDs, groupID) ||
			(principal != nil && !principal.Policy.AllowsGroup("accounts.read", resource, groupID))) {
			continue
		}
		for _, row := range service.AccountModelServiceRows(account) {
			if row.Hidden && !includeHidden {
				continue
			}
			if search != "" && !strings.Contains(strings.ToLower(row.AccountName), search) &&
				!strings.Contains(strings.ToLower(row.ModelID), search) &&
				!strings.Contains(strings.ToLower(row.Metadata.DisplayName), search) {
				continue
			}
			for _, serviceKind := range row.ServiceKinds {
				kindStatus, _ := purposeStatus(row, serviceKind)
				if status == "" || kindStatus == status {
					counts[serviceKind]++
				}
			}
			if kind != "" {
				if !slices.Contains(row.ServiceKinds, kind) {
					continue
				}
				row.IntegrationStatus, row.BlockingReason = purposeStatus(row, kind)
			}
			if status != "" && row.IntegrationStatus != status {
				continue
			}
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].AccountID == rows[j].AccountID {
			return rows[i].ModelID < rows[j].ModelID
		}
		return rows[i].AccountID < rows[j].AccountID
	})
	total := len(rows)
	start := total
	// Check before multiplication so arbitrarily large valid page numbers cannot
	// overflow and produce a negative slice boundary.
	if page-1 <= total/pageSize {
		start = (page - 1) * pageSize
	}
	if start > total {
		start = total
	}
	end := start + min(pageSize, total-start)
	items := rows[start:end]
	if err := h.accountTestService.AttachModelServiceCallObservations(c.Request.Context(), items, kind); err != nil {
		response.Error(c, http.StatusServiceUnavailable, "历史调用观测查询失败")
		return
	}
	response.Success(c, gin.H{"items": items, "total": total, "page": page, "page_size": pageSize, "counts": counts})
}

func (h *AccountHandler) SetModelServiceEnabled(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "账号 ID 无效")
		return
	}
	var request struct {
		ModelID string `json:"model_id" binding:"required"`
		Enabled *bool  `json:"enabled" binding:"required"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Enabled == nil || strings.TrimSpace(request.ModelID) == "" {
		response.BadRequest(c, "请提供模型 ID 与启用状态")
		return
	}
	account, err := h.adminService.GetAccount(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	resource := adminaccess.Account{ID: account.ID, GroupIDs: account.GroupIDs, Type: account.Type, Platform: account.Platform}
	if principal := adminaccess.RestrictedFromContext(c.Request.Context()); principal != nil && !principal.Policy.AllowsAccount("accounts.models.write", resource) {
		response.Forbidden(c, "无权修改此账号的模型")
		return
	}
	model := strings.TrimSpace(request.ModelID)
	updated, err := h.adminService.SetAccountModelServiceEnabled(c.Request.Context(), id, model, *request.Enabled)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if h.modelServicesGateway != nil {
		h.modelServicesGateway.InvalidateAvailableModelsCache(nil, "")
	}
	response.Success(c, gin.H{"account_id": id, "model_id": model, "hidden": service.IsModelServiceModelHidden(updated, model), "enabled": updated.IsModelSupported(model)})
}
