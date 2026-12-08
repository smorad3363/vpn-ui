package sub

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/network"
)

func TestOpenVPNSubscriptionHEAD(t *testing.T) {
	newSubTestDB(t)
	const subID = "preview-openvpn"
	inbound := seedSubInbound(t, model.OPENVPN, 1194, "openvpn", subClient("preview", subID))
	settings, err := json.Marshal(map[string]any{
		"clients":        []map[string]any{subClient("preview", subID)},
		"caCert":         "profile-ca",
		"tlsCryptEnable": false,
		"tcpEnable":      true,
		"udpEnable":      false,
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
			wantHeader: "upload=", wantBody: "trojan://", wantStatus: http.StatusOK,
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
				if method == http.MethodGet && !strings.Contains(string(body), tc.wantBody) {
					t.Fatalf("GET body does not contain %q", tc.wantBody)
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
		if tc.method == http.MethodGet && !strings.Contains(string(body), "trojan://") {
			t.Fatal("GET did not return the same OpenVPN connection card")
		}
	}
}
