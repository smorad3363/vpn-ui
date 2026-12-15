package main

import (
	"fmt"
	"log/syslog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/mhsanaei/3x-ui/v2/web/service"
)

const ovpnReconnectGrace = 20 * time.Second
const ovpnDeferredSlots = 32

// One deferred worker per account and a bounded global pool, with kernel-owned
// locks inherited by the worker. Never sleep inside the synchronous auth hook.
// Only a valid password and a confirmed occupied slot enter this path.
func ovpnDeferredLock(path string) *os.File {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil
	}
	return f
}
func ovpnStartDeferred(id int, proto, user, peer string) bool {
	control := os.Getenv("auth_control_file")
	if control == "" || user == "" || service.ValidateVpnUsername(user) != nil {
		return false
	}
	f, e := os.OpenFile(control, os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return false
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() {
		return false
	}
	dir := fmt.Sprintf("/etc/openvpn/server-%d", id)
	root := filepath.Join(dir, "reject-waiters")
	if os.MkdirAll(root, 0700) != nil {
		return false
	}
	own := ovpnDeferredLock(filepath.Join(root, user))
	if own == nil {
		return false
	}
	defer own.Close()
	pool := "/var/run/openvpn/reject-worker-slots"
	if os.MkdirAll(pool, 0700) != nil {
		return false
	}
	var slot *os.File
	for i := 0; i < ovpnDeferredSlots; i++ {
		slot = ovpnDeferredLock(filepath.Join(pool, strconv.Itoa(i)))
		if slot != nil {
			break
		}
	}
	if slot == nil {
		return false
	}
	defer slot.Close()
	exe, e := os.Executable()
	if e != nil {
		return false
	}
	// No credentials are passed to the worker or written to disk.
	cmd := exec.Command(exe, "openvpn-auth-wait", strconv.Itoa(id), proto, user, peer, control)
	cmd.ExtraFiles = []*os.File{f, own, slot}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if e = cmd.Start(); e != nil {
		return false
	}
	return cmd.Process.Release() == nil
}

func ovpnDeferredAuth(id int, user string) int {
	proto := os.Getenv("stargate_transport")
	peer := ovpnAuthPeer(proto, true)
	decision := ovpnSingleTry(fmt.Sprintf("/etc/openvpn/server-%d", id), "/var/run/openvpn", id, proto, user, peer, time.Now(), false)
	switch decision {
	case ovpnAllowed:
		return 0
	case ovpnOccupied, ovpnPending:
		if ovpnStartDeferred(id, proto, user, peer) {
			ovpnAuthLog(id, proto, user, "grace_wait")
			return 2
		}
		ovpnAuthLog(id, proto, user, "waiter_busy_or_unavailable")
		return 1
	case ovpnBlocked:
		ovpnAuthLog(id, proto, user, "temporary_block")
	default:
		ovpnAuthLog(id, proto, user, "admission_state_unavailable")
	}
	return 1
}

func openvpnAuthWait() {
	if len(os.Args) != 7 {
		return
	}
	id, e := strconv.Atoi(os.Args[2])
	if e != nil || id <= 0 {
		return
	}
	proto, user, peer, path := os.Args[3], os.Args[4], os.Args[5], os.Args[6]
	f := os.NewFile(3, "auth-control")
	if f == nil {
		return
	}
	defer f.Close()
	// Keep the per-account and global worker locks for this process lifetime.
	own := os.NewFile(4, "account-lock")
	slot := os.NewFile(5, "worker-slot")
	if own == nil || slot == nil {
		return
	}
	defer own.Close()
	defer slot.Close()
	info, e := f.Stat()
	if e != nil {
		return
	}
	valid := func() bool { st, e := os.Lstat(path); return e == nil && os.SameFile(info, st) }
	dir := fmt.Sprintf("/etc/openvpn/server-%d", id)
	deadline := time.Now().Add(ovpnReconnectGrace)
	for {
		if !valid() {
			ovpnAuthLog(id, proto, user, "wait_cancelled")
			return
		} // client abandoned the pending authentication; no strike
		now := time.Now()
		expired := !now.Before(deadline)
		decision := ovpnSingleTry(dir, "/var/run/openvpn", id, proto, user, peer, now, expired)
		if decision == ovpnAllowed {
			if valid() {
				if _, err := f.WriteAt([]byte("1"), 0); err == nil {
					ovpnAuthLog(id, proto, user, "grace_admitted")
					return
				}
			}
			ovpnCancelPending(dir, user, peer)
			return
		}
		if (decision != ovpnOccupied && decision != ovpnPending) || expired {
			reason := "admission_state_unavailable"
			switch decision {
			case ovpnOccupied:
				reason = "live_session_limit"
			case ovpnPending:
				reason = "pending_reservation_timeout_no_strike"
			case ovpnBlocked:
				reason = "temporary_block"
			}
			ovpnAuthLog(id, proto, user, reason)
			if valid() {
				_, _ = f.WriteAt([]byte("0"), 0)
			}
			return
		}
		sleep := time.Until(deadline)
		if sleep > 250*time.Millisecond {
			sleep = 250 * time.Millisecond
		}
		if sleep > 0 {
			time.Sleep(sleep)
		}
	}
}

func ovpnAuthLog(id int, proto, user, reason string) {
	if user == "" || service.ValidateVpnUsername(user) != nil {
		return
	}
	w, err := syslog.New(syslog.LOG_INFO|syslog.LOG_DAEMON, "stargate-openvpn-auth")
	if err != nil {
		fmt.Fprintf(os.Stderr, "OpenVPN admission inbound=%d transport=%q user=%q reason=%s\n", id, proto, user, reason)
		return
	}
	defer w.Close()
	_ = w.Info(fmt.Sprintf("inbound=%d transport=%q user=%q reason=%s", id, proto, user, reason))
}
