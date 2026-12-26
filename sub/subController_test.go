package sub

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/network"
)

func TestCredentialVPNSubscriptionAndExport(t *testing.T) {
	newSubTestDB(t)
	const subID = "manual-vpn"
	const email = "vpn-client"
	const password = "pw <&> [[1 + 1]]"
	const host = "vpn.example.com"
	const port = 52170
	const subPath = "/sub/"
	if err := database.GetDB().Create(&model.Setting{Key: "subPath", Value: subPath}).Error; err != nil {
		t.Fatal(err)
	}
	enabled := subClient(email, subID)
	enabled["password"] = password
	enabled["id"] = "vpn-login"
	disabled := subClient("disabled-client", subID)
	disabled["enable"] = false
	other := subClient("other-client", "other-sub")
	inbound := seedSubInbound(t, model.L2TP, port, "Manual VPN", enabled, disabled, other)
	settings, err := json.Marshal(map[string]any{
		"clients":     []map[string]any{enabled, disabled, other},
		"ipsecEnable": true,
		"ipsecPsk":    "shared-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Model(inbound).Update("settings", string(settings)).Error; err != nil {
		t.Fatal(err)
	}
	seedTraffic(t, inbound.Id, email, 0, 0, gb, 0)

	router, err := NewServer().initRouter()
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + host + subPath + subID
	raw := httptest.NewRecorder()
	router.ServeHTTP(raw, httptest.NewRequest(http.MethodGet, url, nil))
	if raw.Code != http.StatusOK || raw.Body.Len() == 0 ||
		!strings.Contains(raw.Header().Get("Subscription-Userinfo"), fmt.Sprintf("total=%d", gb)) {
		t.Fatalf("raw response: HTTP %d, %q, usage %q", raw.Code, raw.Body.String(), raw.Header().Get("Subscription-Userinfo"))
	}

	body := strings.TrimSpace(raw.Body.String())
	if decoded, err := base64.StdEncoding.DecodeString(body); err == nil {
		body = strings.TrimSpace(string(decoded))
	}
	card, err := neturl.Parse(body)
	if err != nil || card.Scheme != "trojan" || card.User.Username() != password ||
		card.Fragment != "L2TP/IPsec user=vpn-login pass="+password+" psk=shared-key" {
		t.Fatal("expected one escaped L2TP/IPsec credential card")
	}

	page := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, url, nil)
	request.Header.Set("Accept", "text/html")
	router.ServeHTTP(page, request)
	if page.Code != http.StatusOK {
		t.Fatalf("subscription page: HTTP %d", page.Code)
	}
	pageHTML := page.Body.String()
	visibleValues := html.UnescapeString(pageHTML)
	for _, value := range []string{"L2TP/IPsec", host, fmt.Sprintf(">%d<", port), "vpn-login", "shared-key", password} {
		if !strings.Contains(visibleValues, value) {
			t.Errorf("subscription page missing %q", value)
		}
	}
	for _, value := range []string{"trojan://", password, "disabled-client", "other-client"} {
		if strings.Contains(pageHTML, value) {
			t.Errorf("subscription page contains %q", value)
		}
	}

	files, err := RenderSalesConfig(subID, host)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "connection-details.txt" {
		t.Fatalf("want only the manual settings export, got %+v", files)
	}
	want := fmt.Sprintf("L2TP/IPsec (Manual VPN)\nHost = %s\nPort = %d\nUsername = %s\nPassword = %s\nPSK = shared-key\n", host, port, "vpn-login", password)
	if files[0].Content != want {
		t.Errorf("manual settings export = %q, want %q", files[0].Content, want)
	}
}

func TestOpenVPNSubscriptionHEAD(t *testing.T) {
	newSubTestDB(t)
	const subID = "preview-openvpn"
	const port = 45149
	inbound := seedSubInbound(t, model.OPENVPN, port, "openvpn", subClient("preview", subID))
	settings, err := json.Marshal(map[string]any{
		"clients":        []map[string]any{subClient("preview", subID)},
		"caCert":         "profile-ca",
		"tlsCryptEnable": false,
		"tcpEnable":      true,
		"udpEnable":      true, // A legacy DB can still contain this setting.
		"separatePorts":  false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Model(inbound).Update("settings", string(settings)).Error; err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	ctrl := &SUBController{subPath: "/sub/", subService: subSvc()}
	ctrl.initRouter(router.Group("/"))
	server := httptest.NewServer(router)
	defer server.Close()

	for _, tc := range []struct {
		path, header, wantHeader, wantBody string
		wantStatus                         int
	}{
		{
			path: "/sub/" + subID, header: "Subscription-Userinfo",
			wantHeader: "upload=", wantBody: "", wantStatus: http.StatusOK,
		},
		{
			path:   fmt.Sprintf("/sub/%s/configs/ovpn-%d-tcp", subID, inbound.Id),
			header: "Content-Disposition", wantHeader: ".ovpn", wantBody: "proto tcp",
			wantStatus: http.StatusOK,
		},
		{
			path:       fmt.Sprintf("/sub/%s/configs/ovpn-%d-udp", subID, inbound.Id),
			wantStatus: http.StatusNotFound, wantBody: "Not found",
		},
	} {
		t.Run(tc.path, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				req, err := http.NewRequest(method, server.URL+tc.path, nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode != tc.wantStatus {
					t.Fatalf("%s status %d, want %d", method, resp.StatusCode, tc.wantStatus)
				}
				if tc.header != "" && !strings.Contains(resp.Header.Get(tc.header), tc.wantHeader) {
					t.Fatalf("%s %s = %q", method, tc.header, resp.Header.Get(tc.header))
				}
				if method == http.MethodHead && len(body) != 0 {
					t.Fatal("HEAD returned a body")
				}
				if method == http.MethodGet && (tc.wantBody == "" && len(body) != 0 || !strings.Contains(string(body), tc.wantBody)) {
					t.Fatalf("GET body does not contain %q", tc.wantBody)
				}
				if method == http.MethodGet && tc.header == "Content-Disposition" && !strings.Contains(string(body), fmt.Sprintf(" %d\n", port)) {
					t.Fatalf("profile does not use inbound port %d", port)
				}
			}
		})
	}
}

func TestLegacyRootOpenVPNAcrossHTTPRedirect(t *testing.T) {
	newSubTestDB(t)
	const enabled = "example--openvpn"
	const disabled = "disabled-openvpn"
	const other = "example--v2ray12"
	seedSubInbound(t, model.OPENVPN, 1194, "openvpn", subClient("legacy-openvpn", enabled))
	inactive := subClient("disabled-openvpn", disabled)
	inactive["enable"] = false
	seedSubInbound(t, model.OPENVPN, 1195, "disabled", inactive)
	seedSubInbound(t, model.Trojan, 1443, "proxy", subClient("other", other))

	router := gin.New()
	ctrl := &SUBController{subPath: "/sub/", subService: subSvc()}
	ctrl.initRouter(router.Group("/"))
	router.NoRoute(ctrl.legacyRootOpenVPN)
	server := httptest.NewUnstartedServer(router)
	server.Listener = network.NewAutoHttpsListener(server.Listener)
	server.StartTLS()
	defer server.Close()
	httpOrigin := "http://" + strings.TrimPrefix(server.URL, "https://")

	for _, tc := range []struct {
		method, target string
		wantStatus     int
	}{
		{http.MethodGet, httpOrigin + "/" + enabled + "?format=raw", http.StatusOK},
		{http.MethodHead, server.URL + "/" + enabled + "?format=raw", http.StatusOK},
		{http.MethodGet, server.URL + "/sub/" + enabled + "?format=raw", http.StatusOK},
		{http.MethodGet, server.URL + "/unknown--openvpn", http.StatusNotFound},
		{http.MethodGet, server.URL + "/" + disabled, http.StatusNotFound},
		{http.MethodGet, server.URL + "/" + other, http.StatusNotFound},
		{http.MethodPost, server.URL + "/" + enabled, http.StatusNotFound},
	} {
		req, err := http.NewRequest(tc.method, tc.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tc.wantStatus {
			t.Fatalf("%s %s got %d, want %d", tc.method, tc.target, resp.StatusCode, tc.wantStatus)
		}
		if tc.wantStatus == http.StatusNotFound {
			if string(body) != "404 page not found" {
				t.Fatalf("unexpected 404 body %q", body)
			}
			continue
		}
		if got, want := resp.Header.Get("Profile-Web-Page-Url"), server.URL+"/sub/"+enabled+"?format=raw"; got != want {
			t.Fatalf("profile URL %q, want %q", got, want)
		}
		if tc.method == http.MethodHead && len(body) != 0 {
			t.Fatal("HEAD returned a body")
		}
		if tc.method == http.MethodGet && len(body) != 0 {
			t.Fatalf("OpenVPN-only subscription returned an importable proxy link: %q", body)
		}
	}
}
