package controller

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
)

const auditSuccessKey = "audit.success"
const auditActorKey = "audit.actor"

func SetAuditActor(c *gin.Context, user *model.User) {
	if user != nil {
		c.Set(auditActorKey, user.Id)
	}
}

func AuditRequests() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		if !strings.Contains(path, "/panel/api/") && !strings.Contains(path, "/panel/sales/") && !strings.HasSuffix(path, "/login") {
			c.Next()
			return
		}
		id := uuid.NewString()
		c.Set("audit.request_id", id)
		started := time.Now()
		capture := beginAPIDetail(c, started)
		defer func() {
			route := c.FullPath()
			// Route templates may include the private panel base path.
			if _, relative, ok := strings.Cut(route, "/panel/api/"); ok {
				route = "/panel/api/" + relative
			} else if _, relative, ok := strings.Cut(route, "/panel/sales/"); ok {
				route = "/panel/sales/" + relative
			} else if strings.HasSuffix(route, "/login") {
				route = "/login"
			} else {
				route = "(unmatched)"
			}
			method := c.Request.Method
			switch method {
			case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch,
				http.MethodHead, http.MethodOptions:
			default:
				method = "(other)"
			}
			elapsed := float64(time.Since(started)) / float64(time.Millisecond)
			event := logger.RequestEvent{
				StartedAt: &started, DurationMS: &elapsed,
				At: time.Now().UTC(), ID: id, Method: method, Route: route,
				Actor: c.GetInt(auditActorKey), IP: c.ClientIP(), HTTP: c.Writer.Status(),
			}
			if value, ok := c.Get(auditSuccessKey); ok {
				if success, ok := value.(bool); ok {
					event.Success = &success
				}
			}
			if capture != nil {
				event.Detail = capture.finish(c)
			}
			logger.RecordRequest(event)
		}()
		c.Next()
	}
}

type loginFailureWindow struct {
	first time.Time
	count int
}

var loginFailureMu sync.Mutex
var loginFailures = map[string]loginFailureWindow{}

func recordLoginFailure(ip string, now time.Time) int {
	loginFailureMu.Lock()
	defer loginFailureMu.Unlock()
	const window = 5 * time.Minute
	entry, exists := loginFailures[ip]
	if !exists && len(loginFailures) >= 4096 {
		var oldest string
		var earliest time.Time
		for addr, cached := range loginFailures {
			if now.Sub(cached.first) >= window {
				delete(loginFailures, addr)
			} else if earliest.IsZero() || cached.first.Before(earliest) {
				oldest, earliest = addr, cached.first
			}
		}
		if len(loginFailures) >= 4096 {
			delete(loginFailures, oldest)
		}
	}
	if entry.first.IsZero() || now.Sub(entry.first) >= window {
		entry = loginFailureWindow{first: now}
	}
	entry.count++
	loginFailures[ip] = entry
	return entry.count
}
