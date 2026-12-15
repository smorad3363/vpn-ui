package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestDeliveryRoutesRequireSuperAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, user := range []*model.User{
		nil,
		{Id: 2, Enable: true, Permissions: model.PermPanelSettings | model.PermCreateClient},
		{Id: 3, Enable: true, IsReseller: true},
	} {
		r := gin.New()
		r.Use(withUser(user))
		base := &BaseController{}
		panel := r.Group("/panel", base.checkLogin)
		NewSalesController(panel)
		for _, route := range []struct{ method, path string }{
			{"GET", "/delivery"},
			{"POST", "/delivery/bots/add"},
			{"POST", "/delivery/bots/delete"},
			{"POST", "/delivery/bindings/save"},
			{"POST", "/delivery/bindings/delete"},
			{"POST", "/delivery/bindings/toggle"},
			{"POST", "/delivery/jobs/retry"},
		} {
			req := httptest.NewRequest(route.method, "/panel/sales"+route.path, strings.NewReader("{}"))
			req.Header.Set("X-Requested-With", "XMLHttpRequest")
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			want := http.StatusOK
			if user == nil {
				want = http.StatusUnauthorized
			}
			if w.Code != want || !strings.Contains(w.Body.String(), `"success":false`) {
				t.Fatalf("route %s %s did not reject unauthorized caller: %d %s", route.method, route.path, w.Code, w.Body.String())
			}
		}
	}
}
