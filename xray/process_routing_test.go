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
)

func TestReloadRoutingKeepsEstablishedStream(t *testing.T) {
	binary, err := filepath.Abs(filepath.Join("..", "corebundle", "core", runtime.GOARCH, "xray"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(binary); os.IsNotExist(err) {
		t.Skip("the bundled Xray core has not been built")
	} else if err != nil {
		t.Fatal(err)
	}
	logger.InitLogger(logging.ERROR)
	temp := t.TempDir()
	t.Setenv("VPNUI_BIN_FOLDER", temp)
	t.Setenv("VPNUI_LOG_FOLDER", temp)
	if err := os.Symlink(binary, GetBinaryPath()); err != nil {
		t.Fatal(err)
	}

	listen := func() net.Listener {
		t.Helper()
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return listener
	}
	echo := listen()
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	api, probe := listen(), listen()
	apiPort, probePort := api.Addr().(*net.TCPAddr).Port, probe.Addr().(*net.TCPAddr).Port
	_ = api.Close()
	_ = probe.Close()

	makeRouting := func(sources string, lastRule string) string {
		return fmt.Sprintf(`{"rules":[
			{"type":"field","inboundTag":["api"],"outboundTag":"api"},
			{"type":"field","inboundTag":["probe"],"source":[%s],"outboundTag":"direct"},
			%s]}`, sources, lastRule)
	}
	const block = `{"type":"field","inboundTag":["probe"],"outboundTag":"blocked"}`
	const old = `"127.0.0.2/32"`
	const both = old + `,"127.0.0.3/32"`
	var config Config
	raw := fmt.Sprintf(`{
		"log":{"loglevel":"warning"},
		"api":{"tag":"api","services":["RoutingService"]},
		"inbounds":[
			{"tag":"api","listen":"127.0.0.1","port":%d,"protocol":"dokodemo-door","settings":{"address":"127.0.0.1"}},
			{"tag":"probe","listen":"127.0.0.1","port":%d,"protocol":"dokodemo-door","settings":{"network":"tcp","address":"127.0.0.1","port":%d}}
		],
		"outbounds":[{"tag":"direct","protocol":"freedom"},{"tag":"blocked","protocol":"blackhole"}],
		"routing":%s
	}`, apiPort, probePort, echo.Addr().(*net.TCPAddr).Port, makeRouting(old, block))
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatal(err)
	}
	p := NewTestProcess(&config, filepath.Join(temp, "config.json"))
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	dial := func(source string) (net.Conn, error) {
		dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}, Timeout: time.Second}
		return dialer.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", probePort))
	}
	exchange := func(c net.Conn, message string) bool {
		_ = c.SetDeadline(time.Now().Add(time.Second))
		if _, err := io.WriteString(c, message); err != nil {
			return false
		}
		got := make([]byte, len(message))
		_, err := io.ReadFull(c, got)
		return err == nil && string(got) == message
	}
	connects := func(source string) bool {
		c, err := dial(source)
		if err != nil {
			return false
		}
		defer c.Close()
		return exchange(c, "new stream")
	}
	for end := time.Now().Add(4 * time.Second); !connects("127.0.0.2"); {
		if time.Now().After(end) {
			t.Fatalf("Xray did not start: %s", p.GetResult())
		}
		time.Sleep(25 * time.Millisecond)
	}
	stream, err := dial("127.0.0.2")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !exchange(stream, "before") || connects("127.0.0.3") {
		t.Fatal("unexpected initial allowlist")
	}

	badRule := `{"type":"field","inboundTag":["probe"],"balancerTag":"missing"}`
	if err := p.ReloadRouting([]byte(makeRouting(both, badRule))); err == nil {
		t.Fatal("invalid routing was accepted")
	}
	if connects("127.0.0.3") || !connects("127.0.0.2") {
		t.Fatal("a rejected table replaced active rules")
	}
	if err := p.ReloadRouting([]byte(makeRouting(both, block))); err != nil {
		t.Fatal(err)
	}
	if !exchange(stream, "after") || !connects("127.0.0.3") || connects("127.0.0.4") {
		t.Fatal("live routing broke the old stream or the new allowlist")
	}
}
