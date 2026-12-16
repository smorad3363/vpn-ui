package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mhsanaei/3x-ui/v2/web/service"
)

// Native OpenVPN replaces an existing CN before client-connect runs. Reject a
// second single-slot session at password verification, before that replacement.
// The reservation covers the interval before the next status snapshot.
const ovpnAuthPendingTTL = 120 * time.Second
const ovpnAuthStatusGrace = 15 * time.Second
const ovpnPendingReclaimGrace = 10 * time.Second

type ovpnSingleState struct {
	Peer         string
	At           time.Time
	Active       bool
	ReleasedPeer string
	ReleasedAt   time.Time
}

func ovpnAuthPeer(proto string, auth bool) string {
	prefixes := []string{"trusted", "untrusted"}
	if auth {
		prefixes[0], prefixes[1] = prefixes[1], prefixes[0]
	}
	for _, p := range prefixes {
		ip := os.Getenv(p + "_ip")
		if ip == "" {
			ip = os.Getenv(p + "_ip6")
		}
		port := os.Getenv(p + "_port")
		n, e := strconv.Atoi(port)
		if net.ParseIP(ip) != nil && e == nil && n > 0 && n <= 65535 {
			return proto + "|" + net.JoinHostPort(net.ParseIP(ip).String(), strconv.Itoa(n))
		}
	}
	return ""
}

func ovpnSinglePolicy(dir, proto, user string) (bool, bool) {
	// Empty transport is only used by old configurations during upgrade.
	if proto == "" {
		return false, true
	}
	if proto != "tcp" && proto != "udp" || user == "" || service.ValidateVpnUsername(user) != nil {
		return false, false
	}
	if ovpnReadStrategy(dir, proto) != "reject" {
		return false, true
	}
	b, e := os.ReadFile(filepath.Join(dir, "blocks-"+proto, user))
	if e != nil {
		return false, false
	}
	parts := strings.Fields(string(b))
	if len(parts) < 2 {
		return false, false
	}
	return len(parts) == 2, true
}

// Status files are rewritten in place. Never treat a partial snapshot as empty.
func ovpnSingleStatus(path, proto, user string) (map[string]bool, time.Time, error) {
	return ovpnSingleStatusMode(path, proto, user, true)
}

// A pending row is not an established session. It can only protect a
// reservation while the handshake is actually still visible.
func ovpnSingleStatusMode(path, proto, user string, establishedOnly bool) (map[string]bool, time.Time, error) {
	for i := 0; i < 8; i++ {
		f, e := os.Open(path)
		if os.IsNotExist(e) {
			return map[string]bool{}, time.Time{}, nil
		}
		if e != nil {
			return nil, time.Time{}, e
		}
		info, e := f.Stat()
		b, re := io.ReadAll(io.LimitReader(f, 16<<20))
		after, ae := f.Stat()
		f.Close()
		if e != nil {
			return nil, time.Time{}, e
		}
		if re != nil {
			return nil, time.Time{}, re
		}
		if ae != nil {
			return nil, time.Time{}, ae
		}
		if !info.ModTime().Equal(after.ModTime()) || info.Size() != after.Size() {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		lines := strings.Split(string(b), "\n")
		out := map[string]bool{}
		complete := false
		for _, l := range lines {
			if strings.TrimSpace(l) == "END" {
				complete = true
			}
			fields := strings.Split(l, "\t")
			// Deferred TLS handshakes have a CLIENT_LIST row but no assigned
			// virtual address. They are not established sessions and must never
			// bypass reservations, bans, or the successful-connect streak reset.
			if len(fields) < 5 || fields[0] != "CLIENT_LIST" || fields[1] != user || (establishedOnly && net.ParseIP(fields[3]) == nil && net.ParseIP(fields[4]) == nil) {
				continue
			}
			h, p, e := net.SplitHostPort(fields[2])
			if e != nil || net.ParseIP(h) == nil {
				return nil, time.Time{}, fmt.Errorf("invalid peer in status")
			}
			out[proto+"|"+net.JoinHostPort(net.ParseIP(h).String(), p)] = true
		}
		if complete {
			return out, info.ModTime(), nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil, time.Time{}, fmt.Errorf("incomplete OpenVPN status")
}

func ovpnSingleLocked(dir, user string, fn func(string, ovpnSingleState) bool) bool {
	root := filepath.Join(dir, "single-auth")
	if e := os.MkdirAll(root, 0700); e != nil {
		return false
	}
	f, e := os.OpenFile(filepath.Join(dir, "single-auth.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return false
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
		return false
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	path := filepath.Join(root, user)
	var state ovpnSingleState
	if b, e := os.ReadFile(path); e == nil {
		if json.Unmarshal(b, &state) != nil {
			return false
		}
	} else if !os.IsNotExist(e) {
		return false
	}
	return fn(path, state)
}
func ovpnSaveSingle(path string, s ovpnSingleState) bool {
	b, e := json.Marshal(s)
	if e != nil {
		return false
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".state-")
	if e != nil {
		return false
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	ce := f.Close()
	if e != nil || ce != nil {
		return false
	}
	return os.Rename(f.Name(), path) == nil
}

type ovpnAdmission int

const (
	ovpnDenied ovpnAdmission = iota
	ovpnAllowed
	ovpnOccupied
	ovpnPending
	ovpnBlocked
)

func ovpnSingleAdmission(dir, statusDir string, id int, proto, user, peer string, now time.Time) bool {
	return ovpnSingleTry(dir, statusDir, id, proto, user, peer, now, false) == ovpnAllowed
}

// A completed grace-period rejection is counted under the same lock as
// admission. Unknown/corrupt state is never treated as a policy violation.
func ovpnSingleTry(dir, statusDir string, id int, proto, user, peer string, now time.Time, count bool) ovpnAdmission {
	enabled, valid := ovpnSinglePolicy(dir, proto, user)
	if !valid {
		return ovpnDenied
	}
	if !enabled {
		return ovpnAllowed
	}
	if peer == "" {
		return ovpnDenied
	}
	decision := ovpnDenied
	ok := ovpnSingleLocked(dir, user, func(path string, state ovpnSingleState) bool {
		active := map[string]bool{}
		stamps := map[string]time.Time{}
		for _, p := range []string{"tcp", "udp"} {
			peers, stamp, e := ovpnSingleStatus(filepath.Join(statusDir, fmt.Sprintf("status-%d-%s.log", id, p)), p, user)
			if e != nil {
				return false
			}
			stamps[p] = stamp
			for k := range peers {
				// The disconnect hook precedes the next 5-second status flush.
				if k == state.ReleasedPeer && !state.ReleasedAt.IsZero() && !stamp.After(state.ReleasedAt) {
					continue
				}
				active[k] = true
			}
		}
		violation, err := service.ReadOpenVPNRejectViolation(dir, user)
		if err != nil {
			return false
		}
		// Never revoke the established owner's TLS reauthentication, even
		// during a temporary ban on new sessions.
		if active[peer] && len(active) == 1 {
			// Same established transport endpoint: TLS reauthentication, not a new device.
			if state.Peer == peer && state.Active {
				decision = ovpnAllowed
				return true
			}
			state.Peer = peer
			state.At = now
			state.Active = true
			decision = ovpnAllowed
			return ovpnSaveSingle(path, state)
		}
		if violation.BlockedUntil > now.UnixMilli() {
			decision = ovpnBlocked
			return true
		}
		busy := func(confirmed bool) bool {
			if !confirmed {
				decision = ovpnPending
				return true // unconfirmed/stale reservation is NEVER a strike
			}
			decision = ovpnOccupied
			if !count {
				return true
			}
			violation.Record(now)
			if violation.BlockedUntil > now.UnixMilli() {
				decision = ovpnBlocked
			}
			return service.SaveOpenVPNRejectViolation(dir, user, violation) == nil
		}
		for k := range active {
			if k != peer {
				ownerProto, _, _ := strings.Cut(k, "|")
				stamp := stamps[ownerProto]
				return busy(!stamp.IsZero() && now.Sub(stamp) <= ovpnAuthStatusGrace)
			}
		}
		ttl := ovpnAuthPendingTTL
		if state.Active {
			ttl = ovpnAuthStatusGrace
			// Only reclaim an established marker after a fresh, complete snapshot on
			// its transport has confirmed the session is gone. Missing/stale status
			// must not allow a newcomer to replace an established session.
			ownerProto, _, _ := strings.Cut(state.Peer, "|")
			stamp := stamps[ownerProto]
			if stamp.IsZero() || now.Sub(stamp) > ovpnAuthStatusGrace || stamp.Before(state.At) {
				if state.Peer == peer {
					decision = ovpnAllowed
					return true
				}
				return busy(false)
			}
		}
		// Reclaim an abandoned pre-connect reservation early, but only
		// after a complete fresh snapshot confirms its endpoint vanished.
		// Never expire a still-visible pending handshake just to admit a rival.
		if state.Peer != "" && !state.Active && state.Peer != peer {
			ownerProto, _, _ := strings.Cut(state.Peer, "|")
			all, stamp, err := ovpnSingleStatusMode(filepath.Join(statusDir, fmt.Sprintf("status-%d-%s.log", id, ownerProto)), ownerProto, user, false)
			if err != nil {
				return busy(false)
			}
			if all[state.Peer] {
				return busy(false)
			}
			if !stamp.IsZero() && !stamp.Before(state.At.Add(ovpnPendingReclaimGrace)) && now.Sub(stamp) <= ovpnAuthStatusGrace {
				ttl = ovpnPendingReclaimGrace
			}
		}
		if state.Peer != "" && now.Sub(state.At) < ttl {
			if state.Peer == peer {
				decision = ovpnAllowed
				return true
			}
			return busy(false)
		}
		state.Peer = peer
		state.At = now
		state.Active = false
		decision = ovpnAllowed
		return ovpnSaveSingle(path, state)
	})
	if !ok {
		return ovpnDenied
	}
	return decision
}

func ovpnSingleUpdate(dir, proto, user, peer string, release bool, now time.Time) bool {
	enabled, valid := ovpnSinglePolicy(dir, proto, user)
	if !valid {
		return release
	}
	if !enabled {
		return true
	}
	if peer == "" {
		return release
	}
	return ovpnSingleLocked(dir, user, func(path string, state ovpnSingleState) bool {
		if release {
			if state.Peer != peer {
				return true
			} // a rejected/older session must not free a new one
			state.Peer = ""
			state.At = time.Time{}
			state.Active = false
			state.ReleasedPeer = peer
			state.ReleasedAt = now
			// The ordinary gap lease may already have expired during a long
			// session. We know the owner actually disconnected, so publish the
			// one-slot release even if that old lease no longer exists.
			if block, err := os.ReadFile(filepath.Join(dir, "blocks-"+proto, user)); err == nil {
				if parts := strings.Fields(string(block)); len(parts) == 2 && net.ParseIP(parts[1]) != nil {
					ovpnWriteRelease(dir, proto, parts[1])
				}
			}
		} else {
			if state.Peer != peer {
				return false
			}
			// A successfully established new session breaks the consecutive
			// rejection streak, not a mere TLS reauthentication.
			if !state.Active {
				v, err := service.ReadOpenVPNRejectViolation(dir, user)
				if err != nil {
					return false
				}
				if v.Consecutive != 0 && v.BlockedUntil <= now.UnixMilli() {
					v.Consecutive = 0
					if service.SaveOpenVPNRejectViolation(dir, user, v) != nil {
						return false
					}
				}
			}
			state.Active = true
			state.At = now
		}
		return ovpnSaveSingle(path, state)
	})
}

func ovpnAdmitSingle(id int, user string) bool {
	proto := os.Getenv("stargate_transport")
	return ovpnSingleAdmission(fmt.Sprintf("/etc/openvpn/server-%d", id), "/var/run/openvpn", id, proto, user, ovpnAuthPeer(proto, true), time.Now())
}

func ovpnUpdateSingle(id int, user string, release bool) bool {
	proto := os.Getenv("stargate_transport")
	ok := ovpnSingleUpdate(fmt.Sprintf("/etc/openvpn/server-%d", id), proto, user, ovpnAuthPeer(proto, false), release, time.Now())
	if !ok {
		fmt.Fprintln(os.Stderr, "OpenVPN single-session state update failed")
	}
	return ok
}

func ovpnCancelPending(dir, user, peer string) {
	ovpnSingleLocked(dir, user, func(path string, state ovpnSingleState) bool {
		if state.Peer != peer || state.Active {
			return true
		}
		state.Peer = ""
		state.At = time.Time{}
		return ovpnSaveSingle(path, state)
	})
}
