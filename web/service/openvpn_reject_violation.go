package service

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Persist across daemon and panel restarts; independent of transient leases.
// Scope to the OpenVPN inbound and login, never to the remote IP (GRE SNAT).
type OpenVPNRejectViolation struct {
	Consecutive   int   `json:"consecutive"`
	Total         int64 `json:"total"`
	BlockedUntil  int64 `json:"blockedUntil"`
	LastViolation int64 `json:"lastViolation"`
}

const OpenVPNRejectThreshold = 5
const OpenVPNRejectBlock = time.Hour

func (v *OpenVPNRejectViolation) Record(now time.Time) {
	if v.BlockedUntil > now.UnixMilli() {
		return
	}
	if v.BlockedUntil != 0 {
		v.Consecutive = 0
		v.BlockedUntil = 0
	}
	v.Consecutive++
	v.Total++
	v.LastViolation = now.UnixMilli()
	if v.Consecutive >= OpenVPNRejectThreshold {
		v.BlockedUntil = now.Add(OpenVPNRejectBlock).UnixMilli()
	}
}
func rejectViolationPath(dir, user string) (string, error) {
	if user == "" || ValidateVpnUsername(user) != nil {
		return "", fmt.Errorf("invalid VPN username")
	}
	return filepath.Join(dir, "reject-violations", user), nil
}
func ReadOpenVPNRejectViolation(dir, user string) (OpenVPNRejectViolation, error) {
	var v OpenVPNRejectViolation
	path, e := rejectViolationPath(dir, user)
	if e != nil {
		return v, e
	}
	data, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return v, nil
	}
	if e != nil {
		return v, e
	}
	e = json.Unmarshal(data, &v)
	return v, e
}

// Called under the single-session admission lock. Atomic rename also lets
// the read-only account list observe complete records without taking the lock.
func SaveOpenVPNRejectViolation(dir, user string, v OpenVPNRejectViolation) error {
	path, e := rejectViolationPath(dir, user)
	if e != nil {
		return e
	}
	root := filepath.Dir(path)
	if e = os.MkdirAll(root, 0700); e != nil {
		return e
	}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(root, ".violation-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
