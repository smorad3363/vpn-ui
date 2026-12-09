package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/service"
)

func TestLegacyVpnClientWritesKeepRunningServices(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, test := range []struct {
		protocol model.Protocol
		networks string
	}{
		{model.L2TP, `"ipRanges":["10.0.80.2-10.0.80.2"],"localIp":"10.0.80.1","userLimit":1`},
		{model.OPENVPN, `"ipRanges":["10.2.80.2-10.2.80.254"],"userLimit":1,"caCert":"fixture-ca","serverCert":"fixture-cert","tlsCrypt":"fixture-key"`},
	} {
		t.Run(string(test.protocol), func(t *testing.T) { checkLegacyVpnClientWrites(t, test.protocol, test.networks) })
	}
}

func checkLegacyVpnClientWrites(t *testing.T, protocol model.Protocol, network string) {
	t.Helper()
	f := newIdorFixture(t)
	base := f.aliInbound
	const first = `{"email":"first-l2tp","id":"first-l2tp","password":"fixture-first","enable":true}`
	const second = `{"email":"next-l2tp","id":"next-l2tp","password":"fixture-next","enable":true}`
	const third = `{"email":"last-l2tp","id":"last-l2tp","password":"fixture-last","enable":true}`
	base.Protocol = protocol
	base.Settings = `{` + network + `,"clients":[` + first + `]}`
	if err := database.GetDB().Save(base).Error; err != nil {
		t.Fatal(err)
	}
	if err := (&service.SettingService{}).SetProvisionedProtocols([]string{string(protocol)}); err != nil {
		t.Fatal(err)
	}
	drainRestartFlag()
	t.Cleanup(func() { drainRestartFlag() })

	post := func(route string, body url.Values, expectInbound bool) {
		t.Helper()
		w := f.as(t, f.ali, http.MethodPost, "/panel/api/inbounds"+route, body.Encode())
		var response struct {
			Success bool            `json:"success"`
			Obj     json.RawMessage `json:"obj"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || !response.Success {
			t.Fatalf("%s: %d %s", route, w.Code, w.Body)
		}
		if (len(response.Obj) != 0 && string(response.Obj) != "null") != expectInbound {
			t.Fatalf("%s changed the legacy response object: %s", route, w.Body)
		}
		if drainRestartFlag() {
			t.Fatalf("%s scheduled a restart", route)
		}
	}
	post("/addClient", url.Values{
		"id": {fmt.Sprint(base.Id)}, "settings": {`{"clients":[` + second + `]}`},
	}, false)

	var saved model.Inbound
	if err := database.GetDB().First(&saved, base.Id).Error; err != nil {
		t.Fatal(err)
	}
	// The legacy bot posts a full settings blob; include the now-expanded pool.
	var settings map[string]json.RawMessage
	if err := json.Unmarshal([]byte(saved.Settings), &settings); err != nil {
		t.Fatal(err)
	}
	settings["clients"] = json.RawMessage("[" + first + "," + second + "," + third + "]")
	body, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	post(fmt.Sprintf("/update/%d", base.Id), url.Values{"settings": {string(body)}}, true)
	got, err := (&service.InboundService{}).GetInbound(base.Id)
	if err != nil {
		t.Fatal(err)
	}
	clients, err := (&service.InboundService{}).GetClients(got)
	if err != nil || len(clients) != 3 {
		t.Fatalf("want all three accounts saved: clients=%d, err=%v", len(clients), err)
	}
}
