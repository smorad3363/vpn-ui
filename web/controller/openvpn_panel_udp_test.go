package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestPanelOpenVPNUDPRoutesRequireSessionAndPermission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, method, path string
		user *model.User
		status int
	}{
		{"anonymous download", "GET", "/panel/openvpn/1/udp", nil, http.StatusUnauthorized},
		{"anonymous status", "GET", "/panel/openvpn/1/udp/status", nil, http.StatusUnauthorized},
		{"anonymous toggle", "POST", "/panel/openvpn/1/udp/status", nil, http.StatusUnauthorized},
		{"ungranted download", "GET", "/panel/openvpn/1/udp", &model.User{Id: 2, Enable: true}, http.StatusOK},
		{"delegated status", "GET", "/panel/openvpn/1/udp/status", &model.User{Id: 2, Enable: true, Permissions: model.PermAccessInbounds}, http.StatusOK},
		{"delegated toggle", "POST", "/panel/openvpn/1/udp/status", &model.User{Id: 2, Enable: true, Permissions: model.PermAccessInbounds}, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.Use(withUser(tc.user))
			base := &BaseController{}
			g := r.Group("/panel", base.checkLogin)
			registerPanelOpenVPNUDPRoutes(g)
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("enable=true"))
			req.Header.Set("X-Requested-With", "XMLHttpRequest")
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), `"success":false`) {
				t.Fatalf("unexpected authorization result: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
