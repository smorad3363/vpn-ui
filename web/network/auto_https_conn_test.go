package network

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestAutoHTTPSRedirectHTTP11(t *testing.T) {
	for _, version := range []string{"1.0", "1.1"} {
		t.Run(version, func(t *testing.T) {
			server, client := net.Pipe()
			defer server.Close()
			defer client.Close()
			deadline := time.Now().Add(5 * time.Second)
			_ = server.SetDeadline(deadline)
			_ = client.SetDeadline(deadline)
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn := NewAutoHttpsConn(server)
				defer conn.Close()
				_, _ = conn.Read(make([]byte, 4096))
			}()
			if _, err := fmt.Fprintf(client, "GET /sub/test?format=raw HTTP/%s\r\nHost: example.test:5021\r\nConnection: close\r\n\r\n", version); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(client)
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line != "HTTP/1.1 307 Temporary Redirect\r\n" {
				t.Fatalf("invalid status line: %q", line)
			}
			// Parse the remainder as an actual HTTP client would.
			h, err := http.ReadResponse(bufio.NewReader(io.MultiReader(
				&singleLine{line: []byte(line)}, reader)), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Body.Close()
			if got := h.Header.Get("Location"); got != "https://example.test:5021/sub/test?format=raw" {
				t.Fatalf("redirect location: %q", got)
			}
			if h.StatusCode != 307 || h.ProtoMajor != 1 || h.ProtoMinor != 1 {
				t.Fatalf("unexpected response: %s %d", h.Proto, h.StatusCode)
			}
			<-done
		})
	}
}

func TestAutoHTTPSRedirectCanonicalSubscriptionHost(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := NewAutoHttpsListenerForHost(raw, "subscriptions.example:5021")
	defer listener.Close()

	for _, tc := range []struct {
		requestHost string
		wantHost    string
	}{
		{requestHost: "panel.example:5021", wantHost: "subscriptions.example:5021"},
		{requestHost: "subscriptions.example:8443", wantHost: "subscriptions.example:8443"},
	} {
		t.Run(tc.requestHost, func(t *testing.T) {
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				_, _ = conn.Read(make([]byte, 4096))
			}()
			transport := &http.Transport{}
			defer transport.CloseIdleConnections()
			client := &http.Client{
				Transport: transport,
				Timeout:   5 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}
			const path = "/sub/test%2Dprofile/configs/ovpn-7-tcp?download=1"
			req, err := http.NewRequest(http.MethodHead, "http://"+listener.Addr().String()+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = tc.requestHost
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			want := "https://" + tc.wantHost + path
			if got := resp.Header.Get("Location"); resp.StatusCode != http.StatusTemporaryRedirect || got != want {
				t.Fatalf("status %d, Location %q, want 307 and %q", resp.StatusCode, got, want)
			}
		})
	}
}

type singleLine struct{ line []byte }

func (s *singleLine) Read(p []byte) (int, error) {
	if len(s.line) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.line)
	s.line = s.line[n:]
	return n, nil
}
