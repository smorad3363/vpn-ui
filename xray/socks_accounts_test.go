package xray

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/op/go-logging"
	"golang.org/x/net/proxy"
)

func TestSocksLiveAccountsKeepOtherStreams(t *testing.T) {
	binary, err := filepath.Abs(filepath.Join("..", "corebundle", "core", runtime.GOARCH, "xray"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(binary); err != nil {
		t.Fatal(err)
	}
	logger.InitLogger(logging.ERROR)
	temp := t.TempDir()
	t.Setenv("VPNUI_BIN_FOLDER", temp)
	t.Setenv("VPNUI_LOG_FOLDER", temp)
	if err = os.Symlink(binary, GetBinaryPath()); err != nil {
		t.Fatal(err)
	}
	listen := func() net.Listener {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		return l
	}
	echo := listen()
	defer echo.Close()
	go func() {
		for {
			c, e := echo.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	a, b, c := listen(), listen(), listen()
	ap, sp, vp := a.Addr().(*net.TCPAddr).Port, b.Addr().(*net.TCPAddr).Port, c.Addr().(*net.TCPAddr).Port
	a.Close()
	b.Close()
	c.Close()
	raw := fmt.Sprintf(`{"log":{"loglevel":"warning"},"api":{"tag":"api","services":["HandlerService","RoutingService"]},"inbounds":[{"tag":"api","listen":"127.0.0.1","port":%d,"protocol":"dokodemo-door","settings":{"address":"127.0.0.1"}},{"tag":"relay","listen":"127.0.0.1","port":%d,"protocol":"socks","settings":{"auth":"password","accounts":[{"user":"alice","pass":"original"}],"udp":false}},{"tag":"vpn","listen":"127.0.0.1","port":%d,"protocol":"dokodemo-door","settings":{"network":"tcp","address":"127.0.0.1","port":%d}}],"outbounds":[{"tag":"direct","protocol":"freedom"}],"routing":{"rules":[{"type":"field","inboundTag":["api"],"outboundTag":"api"}]}}`, ap, sp, vp, echo.Addr().(*net.TCPAddr).Port)
	var config Config
	if err = json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatal(err)
	}
	p := NewTestProcess(&config, filepath.Join(temp, "config.json"))
	if err = p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	dial := func(user, pass string) (net.Conn, error) {
		d, e := proxy.SOCKS5("tcp", fmt.Sprintf("127.0.0.1:%d", sp), &proxy.Auth{User: user, Password: pass}, &net.Dialer{Timeout: time.Second})
		if e != nil {
			return nil, e
		}
		return d.Dial("tcp", echo.Addr().String())
	}
	var alice net.Conn
	for end := time.Now().Add(5 * time.Second); ; {
		alice, err = dial("alice", "original")
		if err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal(err, p.GetResult())
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer alice.Close()
	vpn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", vp), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer vpn.Close()
	check := func(c net.Conn, msg string) {
		t.Helper()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, e := io.WriteString(c, msg); e != nil {
			t.Fatal(e)
		}
		b := make([]byte, len(msg))
		if _, e := io.ReadFull(c, b); e != nil || string(b) != msg {
			t.Fatalf("stream interrupted: %v", e)
		}
	}
	check(alice, "before")
	check(vpn, "before-vpn")
	var api XrayAPI
	if err = api.Init(p.GetAPIPort()); err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	if err = api.SyncSocksAccounts("relay", map[string]string{"alice": "original", "bob": "new"}); err != nil {
		t.Fatal(err)
	}
	bob, err := dial("bob", "new")
	if err != nil {
		t.Fatal(err)
	}
	check(bob, "new")
	bob.Close()
	check(alice, "after-add")
	check(vpn, "after-add-vpn")
	if err = api.SyncSocksAccounts("relay", map[string]string{"alice": "original"}); err != nil {
		t.Fatal(err)
	}
	if bob, e := dial("bob", "new"); e == nil {
		bob.Close()
		t.Fatal("removed account still authenticates")
	}
	check(alice, "after-delete")
	check(vpn, "after-delete-vpn")
	if !p.IsRunning() {
		t.Fatal("core stopped")
	}
}
