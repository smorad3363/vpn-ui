package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

type sharedAccountUpdate struct {
	index    int
	accounts map[string]string
}

// The only allowed differences are routing rules and account lists on known,
// loopback-only relay inbounds. Any topology, auth-mode, transport or other
// configuration change remains a real restart.
func planSharedCoreUpdate(old, next *xray.Config, relayTags map[string]bool) ([]sharedAccountUpdate, bool) {
	if old == nil || next == nil || len(old.InboundConfigs) != len(next.InboundConfigs) {
		return nil, false
	}
	copyOld := *old
	copyOld.InboundConfigs = slices.Clone(old.InboundConfigs)
	copyOld.RouterConfig = next.RouterConfig
	var updates []sharedAccountUpdate
	parse := func(in xray.InboundConfig) (map[string]any, map[string]string, bool) {
		var settings map[string]any
		if json.Unmarshal(in.Settings, &settings) != nil || settings["auth"] != "password" {
			return nil, nil, false
		}
		entries, ok := settings["accounts"].([]any)
		if !ok {
			return nil, nil, false
		}
		users := map[string]string{}
		for _, entry := range entries {
			a, ok := entry.(map[string]any)
			if !ok || len(a) != 2 {
				return nil, nil, false
			}
			user, u := a["user"].(string)
			pass, v := a["pass"].(string)
			if !u || !v || user == "" || pass == "" {
				return nil, nil, false
			}
			if _, exists := users[user]; exists {
				return nil, nil, false
			}
			users[user] = pass
		}
		delete(settings, "accounts")
		return settings, users, true
	}
	for i, a := range old.InboundConfigs {
		b := next.InboundConfigs[i]
		if a.Equals(&b) {
			continue
		}
		if !relayTags[a.Tag] || a.Protocol != "socks" || b.Protocol != "socks" || string(a.Listen) != "\"127.0.0.1\"" || string(b.Listen) != "\"127.0.0.1\"" {
			return nil, false
		}
		aa, _, ok := parse(a)
		bb, users, ok2 := parse(b)
		if !ok || !ok2 || !reflect.DeepEqual(aa, bb) {
			return nil, false
		}
		copyOld.InboundConfigs[i].Settings = b.Settings
		updates = append(updates, sharedAccountUpdate{i, users})
	}
	return updates, copyOld.Equals(next)
}

// Caller holds the core process lock. Errors deliberately never fall through
// to stopping a healthy shared core. Requeue a bounded retry instead.
func (s *XrayService) trySharedCoreUpdate(next *xray.Config) (bool, error) {
	tags := map[string]bool{}
	var inbounds []model.Inbound
	if err := database.GetDB().Select("tag", "protocol").Where("enable = ? AND protocol IN ?", true, []model.Protocol{model.MTPROTO, model.SSH}).Find(&inbounds).Error; err != nil {
		return true, err
	}
	for _, in := range inbounds {
		tags[in.Tag] = true
	}
	old := p.GetConfig()
	updates, ok := planSharedCoreUpdate(old, next, tags)
	if !ok {
		return false, nil
	}
	retry := func(err error) (bool, error) {
		// The watchdog consumes this flag. Avoid spinning on an unavailable API.
		if isNeedXrayRestart.CompareAndSwap(false, true) {
			now := time.Now()
			xrayRestartFirstAt.Store(now.UnixNano())
			xrayRestartReqAt.Store(now.Add(20 * time.Second).UnixNano())
		}
		return true, err
	}
	if !bytes.Equal(old.RouterConfig, next.RouterConfig) {
		if err := p.ReloadRouting(next.RouterConfig); err != nil {
			return retry(err)
		}
	}
	if len(updates) > 0 {
		var api xray.XrayAPI
		if err := api.Init(p.GetAPIPort()); err != nil {
			return retry(err)
		}
		defer api.Close()
		for _, u := range updates {
			in := next.InboundConfigs[u.index]
			if err := api.SyncSocksAccounts(in.Tag, u.accounts); err != nil {
				return retry(fmt.Errorf("live SOCKS reconcile failed on %s: %w", in.Tag, err))
			}
			old.InboundConfigs[u.index].Settings = bytes.Clone(in.Settings)
		}
	}
	logger.Info("Xray shared-core update applied without process restart")
	return true, nil
}
