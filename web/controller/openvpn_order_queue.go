package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const openVPNOrderWait = 15 * time.Second
const openVPNOrderCapacity = 64

// Identity must be explicit; FIFO orders requests, not independent HTTP calls
// from different customers. Never infer an account from the latest creation.
func strictOpenVPNProfiles(in *model.Inbound) bool {
	if in == nil || in.Protocol != model.OPENVPN {
		return false
	}
	var settings struct {
		Strict bool `json:"strictPersonalProfiles"`
	}
	return json.Unmarshal([]byte(in.Settings), &settings) == nil && settings.Strict
}

type openVPNOrderTicket struct {
	ready chan struct{}
	granted bool
}

type openVPNOrderQueue struct {
	waiting []*openVPNOrderTicket
}

var openVPNOrderMu sync.Mutex
var openVPNOrderQueues = make(map[int]*openVPNOrderQueue)

func acquireOpenVPNOrder(parent context.Context, id int) (func(), error) {
	ctx, cancel := context.WithTimeout(parent, openVPNOrderWait)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	t := &openVPNOrderTicket{ready: make(chan struct{})}
	openVPNOrderMu.Lock()
	q := openVPNOrderQueues[id]
	if q == nil {
		q = &openVPNOrderQueue{}
		openVPNOrderQueues[id] = q
		t.granted = true
		close(t.ready)
	} else {
		if len(q.waiting) >= openVPNOrderCapacity {
			openVPNOrderMu.Unlock()
			return nil, errors.New("OpenVPN order queue full")
		}
		q.waiting = append(q.waiting, t)
	}
	openVPNOrderMu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			openVPNOrderMu.Lock()
			defer openVPNOrderMu.Unlock()
			advanceOpenVPNOrderLocked(id, q)
		})
	}
	select {
	case <-t.ready:
		if err := ctx.Err(); err != nil {
			release()
			return nil, err
		}
		return release, nil
	case <-ctx.Done():
		openVPNOrderMu.Lock()
		if t.granted {
			advanceOpenVPNOrderLocked(id, q)
		} else {
			for i, w := range q.waiting {
				if w == t {
					q.waiting = append(q.waiting[:i], q.waiting[i+1:]...)
					break
				}
			}
		}
		openVPNOrderMu.Unlock()
		return nil, ctx.Err()
	}
}

func advanceOpenVPNOrderLocked(id int, q *openVPNOrderQueue) {
	if len(q.waiting) == 0 {
		delete(openVPNOrderQueues, id)
		return
	}
	next := q.waiting[0]
	q.waiting = q.waiting[1:]
	next.granted = true
	close(next.ready)
}

func acquireOpenVPNRequest(c *gin.Context, id int) (func(), error) {
	started := time.Now()
	release, err := acquireOpenVPNOrder(c.Request.Context(), id)
	c.Set("openvpn.queue_wait_ms", time.Since(started).Milliseconds())
	return release, err
}

// Persist only diagnostic metadata, never credentials. Repeated errors share
// one bounded key per inbound and reason; a new occurrence marks it unread.
func openVPNOrderError(c *gin.Context, id, status int, reason, message string, severity int) {
	alert := model.PanelAlert{
		Key: fmt.Sprintf("openvpn-order/%d/%s", id, reason),
		Kind: "openvpn-order",
		Severity: severity,
		Detail: fmt.Sprintf("OpenVPN inbound %d: %s (HTTP %d; queue wait %d ms; request %s)", id, message, status, c.GetInt64("openvpn.queue_wait_ms"), c.GetString("audit.request_id")),
		At: time.Now().UnixMilli(),
		Occurrences: 1,
	}
	if err := database.GetDB().Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"severity": severity, "detail": alert.Detail, "at": alert.At, "seen": false,
			"occurrences": gorm.Expr("panel_alerts.occurrences + 1"),
		}),
	}).Create(&alert).Error; err != nil {
		logger.Warning("OpenVPN order alert persistence failed: ", err)
	}
	c.Header("Cache-Control", "private, no-store")
	if status == 503 {
		c.Header("Retry-After", "1")
	}
	pureJsonMsg(c, status, false, message)
}
