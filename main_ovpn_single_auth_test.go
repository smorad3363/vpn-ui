package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/web/service"
)

func TestOvpnRejectBeforeNativeReplacement(t *testing.T) {
	dir := t.TempDir()
	status := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, p := range []string{"tcp", "udp"} {
		write(filepath.Join(dir, "strategy-"+p), "reject")
		write(filepath.Join(dir, "blocks-"+p, "alice"), "255.255.255.0 10.2.0.2")
		write(filepath.Join(status, "status-1-"+p+".log"), "END\n")
	}
	now := time.Now()
	a, b, c := "tcp|192.0.2.1:1111", "tcp|192.0.2.1:2222", "udp|192.0.2.1:1111"
	admit := func(p, k string) bool { return ovpnSingleAdmission(dir, status, 1, p, "alice", k, now) }
	if !admit("tcp", a) || admit("tcp", b) || admit("udp", c) {
		t.Fatal("gap reservation did not prevent concurrent dial")
	}
	if !ovpnSingleUpdate(dir, "tcp", "alice", a, false, now) {
		t.Fatal("confirm")
	}
	path := filepath.Join(status, "status-1-tcp.log")
	write(path, fmt.Sprintf("CLIENT_LIST\talice\t192.0.2.1:1111\t10.3.0.2\t\nEND\n"))
	now = time.Now().Add(time.Second)
	if !admit("tcp", a) || admit("tcp", b) || admit("udp", c) {
		t.Fatal("live session or TLS reauthentication mishandled")
	}
	if !ovpnSingleUpdate(dir, "tcp", "alice", b, true, now) || admit("tcp", b) {
		t.Fatal("non-owner released live session")
	}
	if !ovpnSingleUpdate(dir, "tcp", "alice", a, true, now) || !admit("udp", c) {
		t.Fatal("redial after disconnect failed")
	}
	if admit("tcp", b) {
		t.Fatal("cross-transport reservation failed")
	}
	write(filepath.Join(dir, "strategy-tcp"), "accept")
	if !admit("tcp", b) {
		t.Fatal("accept strategy changed")
	}
	write(filepath.Join(dir, "strategy-tcp"), "reject")
	write(filepath.Join(dir, "blocks-tcp", "alice"), "255.255.255.0 10.2.0.2 10.2.0.3")
	if !admit("tcp", b) {
		t.Fatal("multi-device policy changed")
	}
}

func TestOvpnSingleConcurrentAuth(t *testing.T) {
	dir := t.TempDir()
	status := t.TempDir()
	for _, p := range []string{"tcp", "udp"} {
		if e := os.MkdirAll(filepath.Join(dir, "blocks-"+p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(dir, "blocks-"+p, "alice"), []byte("255.255.255.0 10.2.0.2"), 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(dir, "strategy-"+p), []byte("reject"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	var wg sync.WaitGroup
	results := make(chan bool, 20)
	now := time.Now()
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results <- ovpnSingleAdmission(dir, status, 1, "tcp", "alice", fmt.Sprintf("tcp|192.0.2.1:%d", 1000+i), now)
		}(i)
	}
	wg.Wait()
	close(results)
	n := 0
	for v := range results {
		if v {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("admitted %d concurrent sessions", n)
	}
	if !ovpnSingleAdmission(dir, status, 1, "udp", "alice", "udp|192.0.2.1:1234", now.Add(ovpnAuthPendingTTL+time.Second)) {
		t.Fatal("abandoned pending reservation was not reclaimed")
	}
}

// Invoked only by the isolated OpenVPN integration harness. No live state or
// credentials are accessed. This tests the real hook environment and ordering.
func TestOvpnSingleHookProcess(t *testing.T) {
	dir := os.Getenv("OVPN_SINGLE_TEST_DIR")
	if dir == "" {
		t.Skip("integration helper")
	}
	proto := os.Getenv("stargate_transport")
	if proto != "tcp" && proto != "udp" {
		os.Exit(1)
	}
	mode := os.Getenv("script_type")
	var ok bool
	switch mode {
	case "user-pass-verify":
		ok = ovpnSingleAdmission(dir, dir, 1, proto, "alice", ovpnAuthPeer(proto, true), time.Now())
	case "client-connect":
		ok = ovpnSingleUpdate(dir, proto, "alice", ovpnAuthPeer(proto, false), false, time.Now())
	case "client-disconnect":
		ok = ovpnSingleUpdate(dir, proto, "alice", ovpnAuthPeer(proto, false), true, time.Now())
	default:
		os.Exit(1)
	}
	if !ok {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestOvpnRejectViolationThreshold(t *testing.T) {
	dir := t.TempDir()
	status := t.TempDir()
	now := time.Now()
	for _, p := range []string{"tcp", "udp"} {
		if e := os.MkdirAll(filepath.Join(dir, "blocks-"+p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(dir, "blocks-"+p, "alice"), []byte("255.255.255.0 10.2.0.2"), 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(dir, "strategy-"+p), []byte("reject"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	a, b := "tcp|192.0.2.1:1111", "udp|192.0.2.1:2222"
	if !ovpnSingleAdmission(dir, status, 1, "tcp", "alice", a, now) {
		t.Fatal("first auth")
	}
	if !ovpnSingleUpdate(dir, "tcp", "alice", a, false, now) {
		t.Fatal("first connect")
	}
	if e := os.WriteFile(filepath.Join(status, "status-1-tcp.log"), []byte("CLIENT_LIST\talice\t192.0.2.1:1111\t10.3.0.2\t\nEND\n"), 0600); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 5; i++ {
		if got := ovpnSingleTry(dir, status, 1, "udp", "alice", b, now, false); got != ovpnOccupied {
			t.Fatal("not occupied", got)
		}
		got := ovpnSingleTry(dir, status, 1, "udp", "alice", b, now, true)
		if (i < 4 && got != ovpnOccupied) || (i == 4 && got != ovpnBlocked) {
			t.Fatal("wrong threshold", i, got)
		}
	}
	if !ovpnSingleAdmission(dir, status, 1, "tcp", "alice", a, now) {
		t.Fatal("incumbent reauth denied")
	}
	if !ovpnSingleUpdate(dir, "tcp", "alice", a, true, now.Add(time.Second)) {
		t.Fatal("release")
	}
	if got := ovpnSingleTry(dir, status, 1, "udp", "alice", b, now.Add(time.Second), true); got != ovpnBlocked {
		t.Fatal("ban bypass", got)
	}
	v, e := service.ReadOpenVPNRejectViolation(dir, "alice")
	if e != nil || v.Total != 5 || v.Consecutive != 5 || v.BlockedUntil != now.Add(time.Hour).UnixMilli() {
		t.Fatal("wrong record", v, e)
	}
	if !ovpnSingleAdmission(dir, status, 1, "udp", "alice", b, now.Add(time.Hour+time.Second)) {
		t.Fatal("expired ban still active")
	}
	if !ovpnSingleUpdate(dir, "udp", "alice", b, false, now.Add(time.Hour+time.Second)) {
		t.Fatal("connect after expiry")
	}
	v, e = service.ReadOpenVPNRejectViolation(dir, "alice")
	if e != nil || v.Total != 5 || v.Consecutive != 0 {
		t.Fatal("streak not reset", v, e)
	}
}

func TestOvpnRejectPendingStatusIsNotEstablished(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.log")
	if err := os.WriteFile(path, []byte("CLIENT_LIST\talice\t192.0.2.1:1111\t\t\nCLIENT_LIST\talice\t192.0.2.1:2222\t10.3.0.2\t\nEND\n"), 0600); err != nil {
		t.Fatal(err)
	}
	peers, _, err := ovpnSingleStatus(path, "tcp", "alice")
	if err != nil || len(peers) != 1 || !peers["tcp|192.0.2.1:2222"] {
		t.Fatalf("unexpected established peers: %v, %v", peers, err)
	}
}

func TestOvpnAbandonedReservationNoStrike(t *testing.T) {
	dir, status := t.TempDir(), t.TempDir()
	now := time.Now()
	for _, p := range []string{"tcp", "udp"} {
		if e := os.MkdirAll(filepath.Join(dir, "blocks-"+p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(dir, "blocks-"+p, "alice"), []byte("255.255.255.0 10.2.0.2"), 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(dir, "strategy-"+p), []byte("reject"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	a, b := "tcp|192.0.2.1:1111", "udp|192.0.2.1:2222"
	if !ovpnSingleAdmission(dir, status, 1, "tcp", "alice", a, now) {
		t.Fatal("reserve")
	}
	for i := 0; i < 5; i++ {
		if got := ovpnSingleTry(dir, status, 1, "udp", "alice", b, now.Add(time.Second), true); got != ovpnPending {
			t.Fatal(got)
		}
	}
	v, e := service.ReadOpenVPNRejectViolation(dir, "alice")
	if e != nil || v.Total != 0 {
		t.Fatal(v, e)
	}
	path := filepath.Join(status, "status-1-tcp.log")
	if e := os.WriteFile(path, []byte("END\n"), 0600); e != nil {
		t.Fatal(e)
	}
	fresh := now.Add(11 * time.Second)
	if e := os.Chtimes(path, fresh, fresh); e != nil {
		t.Fatal(e)
	}
	if !ovpnSingleAdmission(dir, status, 1, "udp", "alice", b, fresh) {
		t.Fatal("abandoned reservation not reclaimed")
	}
}
