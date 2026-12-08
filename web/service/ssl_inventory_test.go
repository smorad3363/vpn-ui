package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func inventoryTestWrite(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
}

func inventoryTestProfile(t *testing.T, name string, cert testCert) *SSLStore {
	t.Helper()
	root, err := SSLProfileRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenSSLStore(root)
	if err != nil {
		t.Fatal(err)
	}
	stageInventoryTestCertificate(t, store, cert)
	return store
}

func stageInventoryTestCertificate(t *testing.T, store *SSLStore, cert testCert) {
	t.Helper()
	version, err := store.Stage(SSLIdentifierSetKey([]string{"panel.example.test"}), cert.certPEM, cert.keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Activate(version); err != nil {
		t.Fatal(err)
	}
}

func TestSSLInventoryShowsTheCertificateActuallyBeingServed(t *testing.T) {
	newAdminDB(t)
	t.Setenv("VPNUI_DB_FOLDER", t.TempDir())
	old := makeTestCert(t, testCertOpts{sans: []string{"panel.example.test"}})
	newCert := makeTestCert(t, testCertOpts{sans: []string{"panel.example.test"}})
	oldStore := inventoryTestProfile(t, "previous", old)
	newStore := inventoryTestProfile(t, "current", newCert)

	pair, err := tls.X509KeyPair(old.certPEM, old.keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_ = conn.(*tls.Conn).Handshake()
			_ = conn.Close()
		}
	}()

	var settings SettingService
	for _, err := range []error{
		settings.SetListen("127.0.0.1"),
		settings.SetPort(listener.Addr().(*net.TCPAddr).Port),
		settings.SetCertFile(newStore.ActiveCertPath()),
		settings.SetKeyFile(newStore.ActiveKeyPath()),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	inventory := (&SSLService{}).Inventory()
	if uses := inventory.Profiles["previous"]; len(uses) != 1 || uses[0].State != "serving" {
		t.Fatalf("previous certificate usage: %#v", uses)
	}
	if uses := inventory.Profiles["current"]; len(uses) != 1 || uses[0].State != "pending" {
		t.Fatalf("current certificate usage: %#v", uses)
	}
	if err := DeleteSSLProfile("previous"); err == nil {
		t.Fatal("profile that is still being served was deleted")
	}
	if _, err := os.Stat(oldStore.ActiveCertPath()); err != nil {
		t.Fatal(err)
	}
}

func TestSSLInventoryImportsAnExistingPair(t *testing.T) {
	newAdminDB(t)
	dir := t.TempDir()
	t.Setenv("VPNUI_DB_FOLDER", dir)
	cert := makeTestCert(t, testCertOpts{sans: []string{"panel.example.test"}})
	certPath := filepath.Join(dir, "cert", "fullchain.pem")
	inventoryTestWrite(t, certPath, cert.certPEM)
	inventoryTestWrite(t, filepath.Join(dir, "cert", "privkey.pem"), cert.keyPEM)
	svc := &SSLService{}
	inventory := svc.Inventory()
	var id string
	for _, entry := range inventory.External {
		if entry.Path == certPath && entry.Importable {
			id = entry.ID
		}
	}
	if id == "" {
		t.Fatal("external pair is missing or cannot be imported")
	}
	if err := svc.ImportInventoryCertificate(id); err != nil {
		t.Fatal(err)
	}
	name := SSLProfileNameFor(cert.leaf.DNSNames)
	if SSLAutoRenewEnabled(name) {
		t.Fatal("an imported certificate without ACME state was given automatic renewal")
	}
	if err := svc.ImportInventoryCertificate(id); err == nil {
		t.Fatal("created a duplicate profile for the imported certificate")
	}
}

func TestSSLInventoryReadsNginxIncludesAndOtherServiceReferences(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "nginx.conf")
	include := filepath.Join(dir, "available", "site.conf")
	cert := filepath.Join(dir, "site cert.pem")
	key := filepath.Join(dir, "site key.pem")
	inventoryTestWrite(t, conf, []byte(`http { include enabled/*.conf; }`))
	inventoryTestWrite(t, include, []byte(fmt.Sprintf(`server {
		listen 127.0.0.1:15031 ssl;
		server_name panel.example.test;
		ssl_certificate %q;
		ssl_certificate_key %q;
		location / { return 200 "}"; }
	}`, cert, key)))
	if err := os.MkdirAll(filepath.Join(dir, "enabled"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(include, filepath.Join(dir, "enabled", "site.conf")); err != nil {
		t.Fatal(err)
	}
	sites, err := readNginxSSLSites(sslNginxInstance{config: conf})
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 1 || sites[0].certPath != cert || sites[0].keyPath != key || sites[0].cert.file != include ||
		len(sites[0].endpoints) != 1 || sites[0].endpoints[0].addr != "127.0.0.1:15031" {
		t.Fatalf("unexpected nginx inventory: %#v", sites)
	}

	for kind, content := range map[string]string{
		"Apache":  fmt.Sprintf("SSLCertificateFile %q\nSSLCertificateKeyFile %q\n", cert, key),
		"HAProxy": fmt.Sprintf("bind *:443 ssl crt %q\n", cert),
		"Caddy":   fmt.Sprintf("tls %q %q\n", cert, key),
	} {
		if refs := externalSSLFileReferences(kind, conf, content); len(refs) != 1 || refs[0].cert != cert {
			t.Errorf("%s references: %#v", kind, refs)
		}
	}
}

// Run against a real nginx master in an isolated loopback fixture. The preview
// workflow supplies nginx and runs this test as root, matching a panel install.
func TestSSLInventoryNginxApplyRollbackAndRenewal(t *testing.T) {
	binary := os.Getenv("VPNUI_TEST_NGINX")
	if binary == "" || os.Geteuid() != 0 {
		t.Skip("requires root and VPNUI_TEST_NGINX pointing to nginx")
	}
	if !sslTrustedRootFile(binary) {
		t.Fatal("test nginx path is not a trusted root-owned file")
	}
	newAdminDB(t)
	dir := t.TempDir()
	t.Setenv("VPNUI_DB_FOLDER", dir)
	host := "panel.example.test"
	old := makeTestCert(t, testCertOpts{sans: []string{host}})
	current := makeTestCert(t, testCertOpts{sans: []string{host}})
	oldCert, oldKey := filepath.Join(dir, "original.crt"), filepath.Join(dir, "original.key")
	inventoryTestWrite(t, oldCert, old.certPEM)
	inventoryTestWrite(t, oldKey, old.keyPEM)
	store := inventoryTestProfile(t, "selected", current)

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := probe.Addr().String()
	probe.Close()
	conf := filepath.Join(dir, "nginx.conf")
	original := []byte(fmt.Sprintf(`user root root;
daemon off;
worker_processes 1;
pid %s/nginx.pid;
error_log stderr;
events { worker_connections 64; }
http {
	access_log off;
	client_body_temp_path %s/client;
	proxy_temp_path %s/proxy;
	fastcgi_temp_path %s/fastcgi;
	uwsgi_temp_path %s/uwsgi;
	scgi_temp_path %s/scgi;
	server {
		listen %s ssl;
		server_name %s;
		ssl_certificate %q;
		ssl_certificate_key %q;
		return 200 "preview";
	}
}`, dir, dir, dir, dir, dir, dir, address, host, oldCert, oldKey))
	inventoryTestWrite(t, conf, original)

	cmd := exec.Command(binary, "-p", dir, "-c", conf)
	log := filepath.Join(dir, "nginx.log")
	diagnostics, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	defer diagnostics.Close()
	cmd.Stdout, cmd.Stderr = diagnostics, diagnostics
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	endpoints := []sslEndpoint{{addr: address, host: host}}
	if err := verifyNginxSSLEndpoints(endpoints, sslLeafDigest(old.leaf.Raw)); err != nil {
		data, _ := os.ReadFile(log)
		t.Fatalf("%v\n%s", err, data)
	}
	site := sslNginxSite{}
	sites, _ := discoverNginxSSL()
	for _, candidate := range sites {
		if candidate.instance.pid == cmd.Process.Pid {
			site = candidate
			break
		}
	}
	if !site.editable {
		t.Fatalf("running nginx site is not editable: %#v", site)
	}
	if err := applyNginxSSLPair(site, store.ActiveCertPath(), filepath.Join(dir, "missing-key.pem"), sslLeafDigest(current.leaf.Raw)); err == nil {
		t.Fatal("invalid configuration unexpectedly applied")
	}
	data, err := os.ReadFile(conf)
	if err != nil || !bytes.Equal(data, original) {
		t.Fatalf("rollback did not restore the original configuration: %v", err)
	}

	svc := &SSLService{}
	if err := svc.ApplyInventoryNginx("selected", site.id); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSSLProfile("selected"); err == nil {
		t.Fatal("profile used by an nginx site was deleted")
	}
	renewed := makeTestCert(t, testCertOpts{sans: []string{host}})
	stageInventoryTestCertificate(t, store, renewed)
	ApplySSLConsumers(store.ActiveCertPath(), SSLFanOutOptions{}, func(step ProvisionStep) {
		if step.Name == "Nginx" && !step.OK {
			t.Errorf("nginx did not reload: %s", step.Msg)
		}
	})
	if err := verifyNginxSSLEndpoints(endpoints, sslLeafDigest(renewed.leaf.Raw)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if cert, _ := readSSLPeer(ctx, endpoints[0]); cert.info == nil || !strings.Contains(strings.Join(cert.info.Identifiers, ","), host) {
		t.Fatal("live inventory has no hostname for the selected certificate")
	}
}
