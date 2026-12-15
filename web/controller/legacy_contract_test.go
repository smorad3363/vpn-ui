package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/web/global"
	"github.com/mhsanaei/3x-ui/v2/web/locale"
	"github.com/op/go-logging"
	"github.com/robfig/cron/v3"
)

type legacyTestServer struct{ cron *cron.Cron }

func (s legacyTestServer) GetCron() *cron.Cron     { return s.cron }
func (s legacyTestServer) GetCtx() context.Context { return context.Background() }
func (s legacyTestServer) GetWSHub() any           { return nil }

// This fixture is copied unchanged to the original release's isolated worktree.
func TestLegacyHTTPContractFixture(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "contract.db")); err != nil {
		t.Fatal(err)
	}
	inbound := model.Inbound{
		UserId: 1, Protocol: model.VLESS, Port: 24781, Tag: "compatibility-inbound",
		Remark: "contract fixture", Settings: `{"clients":[]}`,
		StreamSettings: `{"network":"tcp","security":"none"}`,
	}
	if err := database.GetDB().Create(&inbound).Error; err != nil {
		t.Fatal(err)
	}
	const base = "/test-base/"
	router := gin.New()
	store := cookie.NewStore([]byte("fixture-secret-used-only-in-tests"))
	store.Options(sessions.Options{Path: base, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	router.Use(sessions.Sessions("vpn-ui", store))
	router.Use(func(c *gin.Context) {
		c.Set("base_path", base)
		c.Set("I18n", func(kind locale.I18nType, name string, params ...string) string { return name })
	})
	NewIndexController(router.Group(base))
	previous := global.GetWebServer()
	global.SetWebServer(legacyTestServer{cron.New()})
	t.Cleanup(func() { global.SetWebServer(previous) })
	NewAPIController(router.Group(base), nil)
	rc := os.Getenv("VPNUI_API_CONTRACT_RC") == "1"
	if rc {
		t.Setenv("VPNUI_DB_FOLDER", t.TempDir())
		NewXUIController(router.Group(base))
	}

	var sessionCookie *http.Cookie
	var transcript []any
	var currentSettings map[string]any
	volatile := regexp.MustCompile(`("(created_at|updated_at|createdAt|updatedAt)"\s*:\s*)[0-9]+`)
	call := func(name, method, route string, form url.Values, auth bool, status int, success *bool, jsonBody ...string) {
		t.Helper()
		body, contentType := form.Encode(), "application/x-www-form-urlencoded"
		if len(jsonBody) != 0 {
			body, contentType = jsonBody[0], "application/json"
		}
		request := httptest.NewRequest(method, base+route, strings.NewReader(body))
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("X-Requested-With", "XMLHttpRequest")
		if auth && sessionCookie != nil {
			request.AddCookie(sessionCookie)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != status {
			t.Fatalf("%s: HTTP %d: %s", name, recorder.Code, recorder.Body.String())
		}
		raw := recorder.Body.Bytes()
		var value any = string(raw)
		if success != nil {
			var shape map[string]any
			if err := json.Unmarshal(raw, &shape); err != nil || shape["success"] != *success {
				t.Fatalf("%s: unexpected response body %s (%v)", name, raw, err)
			}
			value = shape
			if settings, ok := shape["obj"].(map[string]any); ok {
				if name == "settings" {
					currentSettings = make(map[string]any, len(settings))
					for key, setting := range settings {
						currentSettings[key] = setting
					}
				}
				if data, ok := settings["settings"].(string); ok {
					settings["settings"] = volatile.ReplaceAllString(data, "${1}0")
				}
			}
		}
		if name == "login" {
			for _, cookie := range recorder.Result().Cookies() {
				if cookie.Name == "vpn-ui" && cookie.Value != "" {
					sessionCookie = cookie
					transcript = append(transcript, []any{cookie.Name, cookie.Path, cookie.HttpOnly, int(cookie.SameSite)})
				}
			}
			if sessionCookie == nil {
				t.Fatal("login did not establish the legacy cookie")
			}
		}
		transcript = append(transcript, []any{name, recorder.Code, value})
	}
	yes, no := true, false
	id := fmt.Sprint(inbound.Id)
	clientId := "7f5a507b-3cee-43d5-ac25-e3c89e4d5022"
	email := "compatibility-user"
	call("unauthenticated", "GET", "panel/api/inbounds/list", nil, false, 404, nil)
	call("wrong-password", "POST", "login", url.Values{"username": {"admin"}, "password": {"invalid-fixture-password"}}, false, 200, &no)
	call("login", "POST", "login", url.Values{"username": {"admin"}, "password": {"admin"}}, false, 200, &yes)
	call("list", "GET", "panel/api/inbounds/list", nil, true, 200, &yes)
	clientBody := func(expiry int64) url.Values {
		settings := fmt.Sprintf(`{"clients":[{"email":%q,"id":%q,"enable":false,"totalGB":10737418240,"expiryTime":%d,"subId":"contract-fixture-sub"}]}`, email, clientId, expiry)
		return url.Values{"id": {id}, "settings": {settings}}
	}
	call("create", "POST", "panel/api/inbounds/addClient", clientBody(4070908800000), true, 200, &yes)
	call("renew", "POST", "panel/api/inbounds/updateClient/"+clientId, clientBody(4073500800000), true, 200, &yes)
	call("traffic", "GET", "panel/api/inbounds/getClientTraffics/"+email, nil, true, 200, &yes)
	call("inbound", "GET", "panel/api/inbounds/get/"+id, nil, true, 200, &yes)
	call("duplicate", "POST", "panel/api/inbounds/addClient", clientBody(4070908800000), true, 200, &no)
	call("delete", "POST", "panel/api/inbounds/"+id+"/delClient/"+clientId, nil, true, 200, &yes)
	if rc {
		var routes []string
		for _, route := range router.Routes() {
			// Precisely allow the three new browser-only OpenVPN UDP controls.
			// Every existing route and every /panel/api route remains in the
			// comparison. The new controls have their own permission tests.
			switch route.Method + " " + route.Path {
			case "GET " + base + "panel/openvpn/:id/udp",
				"GET " + base + "panel/openvpn/:id/udp/status",
				"POST " + base + "panel/openvpn/:id/udp/status":
				continue
			}
			// These new super-admin-only diagnostic controls are additive, not legacy bot routes.
			switch route.Method + " " + strings.TrimPrefix(route.Path, base) {
			case "GET panel/setting/ssl/inventory",
				"POST panel/setting/ssl/inventory/import",
				"POST panel/setting/ssl/inventory/apply-nginx",
				"GET panel/sales/delivery",
				"POST panel/sales/delivery/bindings/delete",
				"POST panel/sales/delivery/bindings/save",
				"POST panel/sales/delivery/bindings/toggle",
				"POST panel/sales/delivery/bots/add",
				"POST panel/sales/delivery/bots/delete",
				"POST panel/sales/delivery/jobs/retry":
				continue
			}
			if !strings.HasPrefix(route.Path, base+"panel/setting/telegram/recovery") &&
				route.Path != base+"panel/sales/requests/detail-settings" {
				routes = append(routes, route.Method+" "+route.Path)
			}
		}
		slices.Sort(routes)
		transcript = append(transcript, []any{"registered RC routes", routes})
		call("settings", "POST", "panel/setting/all", nil, true, 200, &yes)
		if currentSettings == nil {
			t.Fatal("legacy settings payload was missing")
		}
		currentSettings["tgBotBackup"] = true
		currentSettings["tgBotChatId"] = "23"
		updated, err := json.Marshal(currentSettings)
		if err != nil {
			t.Fatal(err)
		}
		call("settings update", "POST", "panel/setting/update", nil, true, 200, &yes, string(updated))
		call("settings update readback", "POST", "panel/setting/all", nil, true, 200, &yes)
		call("recovery defaults", "GET", "panel/sales/recovery", nil, true, 200, &yes)
		call("recovery settings", "POST", "panel/sales/recovery/settings", nil, true, 200, &yes,
			`{"recipient":"","chatId":23,"hours":2,"limitMiB":512}`)
		call("recovery readback", "GET", "panel/sales/recovery", nil, true, 200, &yes)
		call("recovery missing file", "GET", "panel/sales/recovery/download/recovery-fixture", nil, true, 404, nil)
		call("telegram backup API with an inactive bot", "GET", "panel/api/backuptotgbot", nil, true, 200, nil)
	}
	data, err := json.Marshal(transcript)
	if err != nil {
		t.Fatal(err)
	}
	if output := os.Getenv("VPNUI_API_CONTRACT_OUT"); output != "" {
		if err := os.WriteFile(output, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
