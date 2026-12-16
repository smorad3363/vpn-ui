package service

import (
	"encoding/json"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"testing"
)

func TestSharedCoreUpdatePlan(t *testing.T) {
	parse := func(s string) *xray.Config {
		t.Helper()
		var c xray.Config
		if err := json.Unmarshal([]byte(s), &c); err != nil {
			t.Fatal(err)
		}
		return &c
	}
	old := parse(`{"inbounds":[{"tag":"r","protocol":"socks","listen":"127.0.0.1","port":12301,"settings":{"auth":"password","accounts":[{"user":"a","pass":"a"}],"udp":false}}]}`)
	next := parse(`{"inbounds":[{"tag":"r","protocol":"socks","listen":"127.0.0.1","port":12301,"settings":{"auth":"password","accounts":[{"user":"b","pass":"b"}],"udp":false}}]}`)
	tags := map[string]bool{"r": true}
	updates, ok := planSharedCoreUpdate(old, next, tags)
	if !ok || len(updates) != 1 || updates[0].accounts["b"] != "b" {
		t.Fatal("account change not classified as live")
	}
	if _, ok := planSharedCoreUpdate(old, next, nil); ok {
		t.Fatal("unmanaged SOCKS was accepted")
	}
	next.InboundConfigs[0].Port++
	if _, ok := planSharedCoreUpdate(old, next, tags); ok {
		t.Fatal("port change was accepted")
	}
}
