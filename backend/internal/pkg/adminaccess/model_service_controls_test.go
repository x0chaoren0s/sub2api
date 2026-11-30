package adminaccess

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestModelServiceStateRouteUsesModelWritePermission(t *testing.T) {
	for _, tc := range []struct {
		permission string
		allowed    bool
	}{
		{"accounts.read", false}, {"accounts.status", false}, {"accounts.models.write", true},
	} {
		policy := Policy{Rules: []Rule{{Permissions: []string{tc.permission}, GroupIDs: []int64{1}, AccountTypes: []string{"apikey"}}}}
		require.Equal(t, tc.allowed, RouteAllowed(policy, "PUT", "/api/v1/admin/accounts/:id/model-services"), tc.permission)
	}
}
