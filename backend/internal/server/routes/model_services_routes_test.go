//go:build unit

package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type modelServicesRouteAccounts struct{ service.AdminService }

func (*modelServicesRouteAccounts) ListAccountsForSchedulerScoreFilter(context.Context, string, string, string, string, int64, string) ([]service.Account, error) {
	return []service.Account{}, nil
}

func TestModelServicesRegisteredRouteRequiresAdministratorAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name       string
		key        bool
		fullAccess bool
		status     int
	}{
		{"unauthenticated", false, false, http.StatusUnauthorized},
		{"restricted key default deny", true, false, http.StatusForbidden},
		{"full administrator", true, true, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := service.NewSettingService(nil, nil)
			settings.SetScopedAdminKeyRepository(&scopedRouteKeys{})
			policy := adminaccess.Policy{FullAccess: tc.fullAccess}
			if !tc.fullAccess {
				policy.Rules = []adminaccess.Rule{{
					Permissions: []string{"accounts.read"}, GroupIDs: []int64{1}, AccountTypes: []string{"apikey"},
				}}
			}
			key, _, err := settings.CreateScopedAdminKey(context.Background(), service.ScopedAdminKeyInput{
				Name: "model-services route", Enabled: true, Policy: policy, ConfirmFullAccess: tc.fullAccess,
			}, 9)
			require.NoError(t, err)
			users := service.NewUserService(&scopedRouteUsers{}, nil, nil, nil)
			auth := middleware.NewAdminAuthMiddleware(nil, users, settings, nil)
			accountHandler := adminhandler.NewAccountHandler(&modelServicesRouteAccounts{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			h := &handler.Handlers{Admin: &handler.AdminHandlers{
				Account: accountHandler, Setting: adminhandler.NewSettingHandler(settings, nil, nil, nil, nil, nil, nil),
			}}
			r := gin.New()
			RegisterAdminRoutes(r.Group("/api/v1"), h, auth,
				middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() }),
				middleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() }), nil, nil)
			request := httptest.NewRequest(http.MethodGet, "/api/v1/admin/model-services", nil)
			if tc.key {
				request.Header.Set("x-api-key", key)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, request)
			require.Equal(t, tc.status, w.Code, w.Body.String())
		})
	}
}
