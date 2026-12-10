package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
)

func TestRequestAuditRecordsOnlyMetadata(t *testing.T) {
	r := gin.New()
	if err := r.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	r.Use(AuditRequests())
	r.POST("/secret-path/panel/api/action/:id", func(c *gin.Context) {
		SetAuditActor(c, &model.User{Id: 1713})
		pureJsonMsg(c, http.StatusOK, false, "example error")
	})
	const secret = "audit-fixture-secret"
	req := httptest.NewRequest(http.MethodPost, "/secret-path/panel/api/action/"+secret+"?token="+secret, strings.NewReader(secret))
	req.RemoteAddr = "192.0.2.6:1234"
	req.Header.Set("X-Forwarded-For", "192.0.2.7")
	req.Header.Set("X-Real-IP", "192.0.2.8")
	req.Header.Set("Authorization", secret)
	recorder := httptest.NewRecorder()
	r.ServeHTTP(recorder, req)
	rows, err := logger.RequestEvents(func(row logger.RequestEvent) bool { return row.Actor == 1713 })
	if err != nil || len(rows) == 0 {
		t.Fatalf("no request audit event: %v", err)
	}
	row := rows[len(rows)-1]
	if row.IP != "192.0.2.6" || row.Route != "/panel/api/action/:id" || row.HTTP != 200 ||
		row.Success == nil || *row.Success {
		t.Fatalf("unexpected request metadata: %+v", row)
	}
}

func TestSubscriptionAuditCoversUnknownPathsWithoutCredentials(t *testing.T) {
	const ip = "192.0.2.79"
	until := time.Now().Add(time.Minute)
	previous := apiDetailConfig.Swap(&apiDetailSettings{Enabled: true, IP: ip, ExpiresAt: &until})
	t.Cleanup(func() { apiDetailConfig.Store(previous) })
	const secret = "audit-subscriber-secret"

	router := gin.New()
	router.Use(AuditSubscriptionRequests())
	for _, tc := range []struct{ remote, reportedIP string }{
		{ip + ":1234", "192.0.2.80"},
		{"192.0.2.80:1234", ip},
	} {
		req := httptest.NewRequest(http.MethodGet, "https://example.test/sub/"+secret+"/configs/ovpn-127-tcp?token="+secret, nil)
		req.RemoteAddr = tc.remote
		req.Header.Set("X-Forwarded-For", tc.reportedIP)
		req.Header.Set("Authorization", secret)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusNotFound {
			t.Fatalf("unmatched URL returned %d", res.Code)
		}
	}
	rows, err := logger.RequestEvents(func(row logger.RequestEvent) bool {
		return row.StartedAt != nil && row.StartedAt.After(until.Add(-time.Minute)) &&
			(row.IP == ip || row.IP == "192.0.2.80") && strings.HasPrefix(row.Route, "subscription ")
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("subscription audit got %d rows: %v", len(rows), err)
	}
	row := rows[0]
	if row.IP != ip || row.HTTP != 404 || row.Method != http.MethodGet ||
		row.Route != "subscription https /sub/{value}/configs/ovpn-{inbound}-tcp" {
		t.Fatalf("unexpected request metadata: %+v", row)
	}
	data, _ := json.Marshal(row)
	if strings.Contains(string(data), secret) {
		t.Fatal("subscription credentials reached the audit log")
	}
}

func TestLoginAttemptsTimeWindow(t *testing.T) {
	now := time.Now()
	if got := recordLoginFailure("192.0.2.171", now); got != 1 {
		t.Fatal(got)
	}
	if got := recordLoginFailure("192.0.2.171", now.Add(time.Minute)); got != 2 {
		t.Fatal(got)
	}
	if got := recordLoginFailure("192.0.2.171", now.Add(5*time.Minute)); got != 1 {
		t.Fatal(got)
	}
}
