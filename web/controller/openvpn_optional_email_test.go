package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/op/go-logging"
)

// Exercise the actual existing API route with two clients on the same inbound.
// A legacy bot must get the generic profile, never a guessed customer's password.
func TestOpenVPNOptionalEmailAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "openvpn-api.db")); err != nil {
		t.Fatal(err)
	}
	in := model.Inbound{
		UserId: 1, Protocol: model.OPENVPN, Port: 1195, Enable: true,
		Tag: "openvpn-optional-email-test", Listen: "vpn.example",
		Settings: `{"tlsCryptEnable":false,"separatePorts":false,"caCert":"-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----","clients":[{"email":"alice","id":"login-a","password":"pass-a","enable":true},{"email":"bob","id":"login-b","password":"pass-b","enable":true}]}`,
	}
	if err := database.GetDB().Create(&in).Error; err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(withUser(&model.User{Id: 1, Enable: true, IsSuperAdmin: true}))
	api := &APIController{}
	g := r.Group("/panel/api/inbounds", api.checkAPIAuth)
	NewInboundController(g)
	path := fmt.Sprintf("/panel/api/inbounds/%d/ovpn/tcp", in.Id)
	get := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+query, nil))
		return w
	}
	generic := get("")
	if generic.Code != 200 || generic.Header().Get("Content-Type") != "application/x-openvpn-profile" ||
		generic.Header().Get("Content-Disposition") != "attachment; filename=client-tcp.ovpn" {
		t.Fatal("legacy download contract changed")
	}
	body := generic.Body.String()
	if !strings.Contains(body, "\nauth-user-pass\n") || strings.Contains(body, "<auth-user-pass>") ||
		strings.Contains(body, "pass-a") || strings.Contains(body, "pass-b") {
		t.Fatal("legacy download must not disclose account credentials")
	}
	for _, query := range []string{"?email=", "?email=%20", "?unrelated=1"} {
		w := get(query)
		if w.Code != 200 || w.Body.String() != body {
			t.Fatalf("legacy response differs for %s", query)
		}
	}
	for _, tc := range []struct{ query, user, pass string }{
		{"?email=alice", "login-a", "pass-a"}, {"?email=bob", "login-b", "pass-b"},
	} {
		w := get(tc.query)
		want := strings.Replace(body, "auth-user-pass\n", "<auth-user-pass>\n"+tc.user+"\n"+tc.pass+"\n</auth-user-pass>\n", 1)
		if w.Code != 200 || w.Body.String() != want || w.Header().Get("Cache-Control") != "private, no-store" ||
			w.Header().Get("Content-Type") != generic.Header().Get("Content-Type") ||
			w.Header().Get("Content-Disposition") != generic.Header().Get("Content-Disposition") {
			t.Fatalf("personal profile contract failed for %s (HTTP %d)", tc.query, w.Code)
		}
	}
	w := get("?email=not-found")
	if w.Code != 404 || strings.Contains(w.Body.String(), "pass-a") || strings.Contains(w.Body.String(), "pass-b") {
		t.Fatal("unknown email must not disclose credentials")
	}

	strict := strings.Replace(in.Settings, "{", `{"strictPersonalProfiles":true,`, 1)
	if err := database.GetDB().Model(&in).Update("settings", strict).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		w = get("")
		if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "pass-a") || strings.Contains(w.Body.String(), "pass-b") {
			t.Fatal("strict download must fail closed")
		}
	}
	w = get("?email=bob")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "pass-b") || strings.Contains(w.Body.String(), "pass-a") {
		t.Fatal("strict download returned the wrong profile")
	}
	var alert model.PanelAlert
	if err := database.GetDB().First(&alert, "key = ?", fmt.Sprintf("openvpn-order/%d/identity_missing", in.Id)).Error; err != nil {
		t.Fatal(err)
	}
	if alert.Occurrences != 2 || alert.Seen || strings.Contains(alert.Detail, "pass-a") || strings.Contains(alert.Detail, "pass-b") {
		t.Fatal("strict download failure was not safely counted")
	}
}
