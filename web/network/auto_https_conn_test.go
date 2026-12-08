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

type singleLine struct{ line []byte }

func (s *singleLine) Read(p []byte) (int, error) {
	if len(s.line) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.line)
	s.line = s.line[n:]
	return n, nil
}
