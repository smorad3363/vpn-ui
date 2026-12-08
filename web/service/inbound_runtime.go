package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/mhsanaei/3x-ui/v2/backend"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

// The install flags belong to the imported database. Only the destination
// filesystem can say whether these daemons are ready to run.
var inboundBundleMu sync.Mutex

func prepareInboundRuntime(inbounds []*model.Inbound, daemon string) error {
	if !backend.Available() {
		return nil
	}
	for _, inbound := range inbounds {
		if !inbound.Enable {
			continue
		}
		inboundBundleMu.Lock()
		defer inboundBundleMu.Unlock()

		if err := ensureInboundDaemon(daemon); err != nil {
			return err
		}
		if inbound.Protocol == model.L2TP {
			return ensureL2tpPPP()
		}
		return nil
	}
	return nil
}

func ensureInboundDaemon(name string) error {
	if _, err := exec.LookPath(daemonBin(name)); err == nil {
		return nil
	}
	if _, err := backend.ExtractOnly([]string{name}); err != nil {
		return fmt.Errorf("extract %s: %w", name, err)
	}
	if _, err := exec.LookPath(daemonBin(name)); err != nil {
		return fmt.Errorf("%s is unavailable on this host and in the panel bundle: %w", name, err)
	}
	return nil
}

func bundledPPPReady() bool {
	for _, path := range []string{backend.PppdBundled, backend.PppdBundled + ".bin"} {
		if _, err := exec.LookPath(path); err != nil {
			return false
		}
	}
	for _, plugin := range []string{"radius.so", "pppol2tp.so"} {
		files, _ := filepath.Glob(filepath.Join(backend.PppdBundleRoot, "lib", "pppd", "*", plugin))
		if len(files) == 0 {
			return false
		}
	}
	return true
}

func ensureL2tpPPP() error {
	if backend.UsingBundledPppd() {
		if !bundledPPPReady() {
			if err := backend.ExtractPppdBundle(); err != nil {
				return fmt.Errorf("extract pppd: %w", err)
			}
		}
		ownPrepareSymlink(backend.PppdSystem, backend.PppdBundled, "l2tp")
		if err := backend.LinkSystemPppd(); err != nil {
			return err
		}
		ownPrepareSymlink(backend.PppdPluginDir, backend.PppdBundleRoot+"/lib/pppd", "l2tp")
		if err := backend.LinkPluginDir(); err != nil {
			return err
		}
		if _, err := os.Stat(backend.PppdPluginDir); err != nil {
			return fmt.Errorf("pppd plugins: %w", err)
		}
	}
	// xl2tpd starts pppd by this absolute path, even if PATH finds a copy elsewhere.
	if _, err := exec.LookPath(backend.PppdSystem); err != nil {
		return fmt.Errorf("L2TP requires pppd: %w", err)
	}
	return nil
}
