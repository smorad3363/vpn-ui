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
)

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
