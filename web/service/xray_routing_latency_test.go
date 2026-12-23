package service

import (
	"bytes"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

// The live route refresh must not expire unrelated accounts or run a traffic
// write transaction inside the global VPN/Xray critical section. Full config
// generation must still reconcile lifecycle state before a core start.
func TestVpnRoutingRefreshDoesNotReconcileTraffic(t *testing.T) {
	newInboundDB(t)
	in := seedTaggedInbound(t, model.L2TP, 1701, []map[string]any{
		{"email": "expired-vpn", "id": "expired-vpn", "password": "test", "enable": true},
	})
	seedTraffic(t, in.Id, "expired-vpn", 0, 0, 0, time.Now().Add(-time.Hour).UnixMilli(), true)
	var s XrayService
	if _, err := s.buildXrayConfig(false); err != nil {
		t.Fatal(err)
	}
	var row xray.ClientTraffic
	if err := database.GetDB().Where("email = ?", "expired-vpn").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if !row.Enable {
		t.Fatal("live routing build reconciled unrelated traffic")
	}
	full, err := s.GetXrayConfig()
	if err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Where("email = ?", "expired-vpn").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Enable {
		t.Fatal("full config generation stopped enforcing expired accounts")
	}
	live, err := s.buildXrayConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(full.RouterConfig, live.RouterConfig) {
		t.Fatal("live and full builds disagree on stable routing rules")
	}
}

// Exercise the shared L2TP/OpenVPN creation lock with independent requests.
// This is the persistence stage, not a live network or HTTP load test.
func TestConcurrentVpnClientCreationPersistence(t *testing.T) {
	newInboundDB(t)
	for _, protocol := range []model.Protocol{model.L2TP, model.OPENVPN} {
		t.Run(string(protocol), func(t *testing.T) {
			in := seedTaggedInbound(t, protocol, 1701, []map[string]any{})
			const count = 6
			payloads := make([]*model.Inbound, count)
			for i := range payloads {
				email := fmt.Sprintf("%s-concurrent-%d", protocol, i)
				payloads[i] = addClientPayload(t, in.Id, map[string]any{
					"email": email, "id": email, "password": "test-" + email, "enable": true,
				})
			}
			start := make(chan struct{})
			errs := make(chan error, count)
			var wg sync.WaitGroup
			for _, data := range payloads {
				wg.Add(1)
				go func(data *model.Inbound) {
					defer wg.Done()
					<-start
					_, err := (&InboundService{}).AddInboundClient(data)
					errs <- err
				}(data)
			}
			close(start)
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatal(err)
				}
			}
			if got := len(readClients(t, in.Id)); got != count {
				t.Fatalf("persisted clients = %d, want %d", got, count)
			}
			var rows int64
			if err := database.GetDB().Model(&xray.ClientTraffic{}).Where("inbound_id = ?", in.Id).Count(&rows).Error; err != nil || rows != count {
				t.Fatalf("traffic rows = %d, err = %v", rows, err)
			}
		})
	}
}
