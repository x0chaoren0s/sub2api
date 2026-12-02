package service

import (
	"net/http/httptest"

	"github.com/gin-gonic/gin"
)

// newTestContext is shared by service tests with and without the unit build tag.
func newTestContext() (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/api/v1/admin/accounts/1/test", nil)
	return c, rec
}
