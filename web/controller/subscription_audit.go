package controller

import (
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/logger"
)

var auditOpenVPNConfig = regexp.MustCompile(`^ovpn-[0-9]+-(tcp|udp)$`)

// AuditSubscriptionRequests includes the separate listener in the timed API
// diagnostic capture. Subscriber IDs are credentials. Keep only the route
// shape, peer address and response status, including for unmatched requests.
func AuditSubscriptionRequests() gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg := currentAPIDetailSettings()
		if !cfg.Enabled {
			c.Next()
			return
		}
		peer, _, _ := net.SplitHostPort(c.Request.RemoteAddr)
		if cfg.IP != "" && cfg.IP != peer {
			c.Next()
			return
		}
		started := time.Now()
		c.Next()
		elapsed := float64(time.Since(started)) / float64(time.Millisecond)
		method := c.Request.Method
		switch method {
		case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodOptions:
		default:
			method = "(other)"
		}
		scheme := "http"
		if c.Request.TLS != nil {
			scheme = "https"
		}
		logger.RecordRequest(logger.RequestEvent{
			StartedAt: &started, DurationMS: &elapsed,
			At: time.Now().UTC(), ID: uuid.NewString(), Method: method,
			Route: "subscription " + scheme + " " + subscriptionRouteShape(c.Request.URL.EscapedPath()),
			IP:    peer, HTTP: c.Writer.Status(),
		})
	}
}

func subscriptionRouteShape(path string) string {
	segments := strings.SplitN(path, "/", 12)
	for i, segment := range segments {
		switch segment {
		case "", "sub", "json", "clash", "configs", "ssh-apps", "renew", "assets",
			"panel", "api", "inbounds", "openvpn", "ovpn", "tcp", "udp":
			continue
		}
		if config := auditOpenVPNConfig.FindStringSubmatch(segment); config != nil {
			segments[i] = "ovpn-{inbound}-" + config[1]
		} else {
			segments[i] = "{value}"
		}
	}
	return strings.Join(segments, "/")
}
