package controller

import (
	"net/http"
	"strings"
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
			event := logger.RequestEvent{
				At: time.Now().UTC(), ID: id, Method: method, Route: route,
				Actor: c.GetInt(auditActorKey), IP: c.ClientIP(), HTTP: c.Writer.Status(),
			}
			if value, ok := c.Get(auditSuccessKey); ok {
				if success, ok := value.(bool); ok {
					event.Success = &success
				}
			}
			logger.RecordRequest(event)
		}()
		c.Next()
	}
}
