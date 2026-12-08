package service

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
)

const sslInventoryFileLimit = 2 << 20

var sslInventoryMu sync.Mutex

type SSLInventory struct {
	Profiles     map[string][]SSLCertificateUse `json:"profiles"`
	External     []SSLExternalCertificate       `json:"external"`
	NginxTargets []SSLNginxTarget               `json:"nginxTargets"`
	Missing      []SSLUnavailableCertificate    `json:"missing"`
	Incomplete   bool                           `json:"incomplete"`
}

type SSLUnavailableCertificate struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type SSLCertificateUse struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	State string `json:"state"`
}

type SSLExternalCertificate struct {
	ID         string              `json:"id"`
	Path       string              `json:"path,omitempty"`
	Info       *SSLCertInfo        `json:"info"`
	Uses       []SSLCertificateUse `json:"uses"`
	Importable bool                `json:"importable"`
}

type SSLNginxTarget struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type sslEndpoint struct {
	addr string
	host string
}

type sslCertificateRef struct {
	kind, name, cert, key string
	inline                string
	endpoints             []sslEndpoint
}

type sslInventoryMaterial struct {
	digest, key string
	info        *SSLCertInfo
	leaf        *x509.Certificate
}

type sslInventorySnapshot struct {
	materials map[string]sslInventoryMaterial
	refs      []sslCertificateRef
	nginx     []sslNginxSite
	observed  map[sslEndpoint]sslInventoryMaterial
	partial   bool
}

func (s *SSLService) Inventory() SSLInventory {
	profiles := ListSSLProfiles()
	snapshot := collectSSLInventory(profiles, true)
	result := SSLInventory{
		Profiles:   make(map[string][]SSLCertificateUse, len(profiles)),
		Incomplete: snapshot.partial,
	}
	present := make(map[string]bool)
	managed := make(map[string]bool)
	for _, profile := range profiles {
		if profile.Active == nil {
			continue
		}
		cert := snapshot.materials[profile.CertPath]
		result.Profiles[profile.Name] = snapshot.uses(profile.CertPath, cert.digest)
		present[cert.digest] = true
		managed[cert.digest] = true
	}
	for _, ref := range snapshot.refs {
		if ref.inline == "" && ref.cert != "" && snapshot.materials[ref.cert].info == nil {
			result.Missing = append(result.Missing, SSLUnavailableCertificate{Name: ref.name, Path: ref.cert})
		}
	}

	paths := make([]string, 0, len(snapshot.materials))
	for path := range snapshot.materials {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		cert := snapshot.materials[path]
		if sslInsideManagedStore(path) || present[cert.digest] && len(snapshot.uses(path, "")) == 0 {
			continue
		}
		row := SSLExternalCertificate{
			ID: sslInventoryID(path, cert.digest), Info: cert.info,
			Uses: snapshot.uses(path, cert.digest), Importable: !managed[cert.digest] && cert.key != "" && cert.info.KeyMatchesLeaf,
		}
		if !strings.HasPrefix(path, "inline:") {
			row.Path = path
		}
		result.External = append(result.External, row)
		present[cert.digest] = true
	}
	// A listener can continue to serve a certificate whose file was removed or
	// replaced. Give that identity a row even when there is no file to import.
	for _, cert := range snapshot.observed {
		if present[cert.digest] {
			continue
		}
		present[cert.digest] = true
		result.External = append(result.External, SSLExternalCertificate{
			ID: cert.digest, Info: cert.info, Uses: snapshot.uses("", cert.digest),
		})
	}
	for _, site := range snapshot.nginx {
		if site.editable && snapshot.observed[site.endpoints[0]].digest != "" {
			result.NginxTargets = append(result.NginxTargets, SSLNginxTarget{ID: site.id, Name: site.name})
		}
	}
	return result
}

// Import accepts the identifier of an inventoried pair. The existing adopter
// validates it and carries renewal state when it belongs to the shell installer.
func (s *SSLService) ImportInventoryCertificate(id string) error {
	sslInventoryMu.Lock()
	defer sslInventoryMu.Unlock()

	profiles := ListSSLProfiles()
	inventory := collectSSLInventory(profiles, true)
	for path, cert := range inventory.materials {
		if sslInventoryID(path, cert.digest) != id {
			continue
		}
		if cert.key == "" || !cert.info.KeyMatchesLeaf || sslInsideManagedStore(path) {
			return errors.New("certificate does not have a usable private key")
		}
		for _, profile := range profiles {
			if inventory.materials[profile.CertPath].digest == cert.digest {
				return errors.New("this certificate already has a managed profile")
			}
		}
		name := SSLProfileNameFor(cert.info.Identifiers)
		if root, _ := SSLProfileRoot(name); pathExists(root) {
			name = name[:min(len(name), 19)] + "-" + cert.digest[:12]
		}
		if root, _ := SSLProfileRoot(name); pathExists(root) {
			return errors.New("this certificate already has a managed profile")
		}
		result, err := s.AdoptCertificate(name, path, cert.key)
		if err != nil {
			return err
		}
		if !result.CarriedAcme || result.LegacyCron {
			return SetSSLAutoRenew(result.Profile, false)
		}
		return nil
	}
	return errors.New("certificate changed or is no longer available")
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

func sslInventoryID(path, digest string) string {
	sum := sha256.Sum256([]byte(path + "\x00" + digest))
	return hex.EncodeToString(sum[:])
}

func collectSSLInventory(profiles []SSLProfileSummary, scanFiles bool) sslInventorySnapshot {
	inventory := sslInventorySnapshot{materials: make(map[string]sslInventoryMaterial)}
	inventory.refs = nativeSSLReferences()
	inventory.refs = append(inventory.refs, otherSSLReferences()...)
	var sites []sslNginxSite
	sites, inventory.partial = discoverNginxSSL()
	inventory.nginx = sites
	for _, site := range sites {
		inventory.refs = append(inventory.refs, sslCertificateRef{
			kind: SSLConsumerNginx, name: site.name, cert: site.certPath, key: site.keyPath, endpoints: site.endpoints,
		})
	}

	for _, profile := range profiles {
		inventory.addFile(profile.CertPath, profile.KeyPath, true)
	}
	for i := range inventory.refs {
		ref := &inventory.refs[i]
		if ref.inline != "" {
			ref.cert = "inline:" + ref.kind + ":" + ref.name
			if cert, err := sslMaterialFromPEM([]byte(ref.inline)); err == nil {
				inventory.materials[ref.cert] = cert
			}
			continue
		}
		inventory.addFile(ref.cert, ref.key, true)
		cert := inventory.materials[ref.cert]
		for j := range ref.endpoints {
			if ref.endpoints[j].host == "" && cert.leaf != nil && len(cert.leaf.DNSNames) != 0 {
				ref.endpoints[j].host = sslProbeName(cert.leaf.DNSNames[0])
			}
		}
	}
	if scanFiles {
		inventory.scanCertificateFiles()
	}
	inventory.observed = probeSSLReferences(inventory.refs)
	return inventory
}

func nativeSSLReferences() []sslCertificateRef {
	if database.GetDB() == nil {
		return nil
	}
	var ss SettingService
	webCert, _ := ss.GetCertFile()
	webKey, _ := ss.GetKeyFile()
	webDomain, _ := ss.GetWebDomain()
	webPort, _ := ss.GetPort()
	webListen, _ := ss.GetListen()
	refs := []sslCertificateRef{{
		kind: SSLConsumerPanel, name: "Panel", cert: sslLocalPath(webCert), key: sslLocalPath(webKey),
		endpoints: localSSLEndpoints(webListen, webPort, webDomain),
	}}
	subCert, _ := ss.GetSubCertFile()
	subKey, _ := ss.GetSubKeyFile()
	subDomain, _ := ss.GetSubDomain()
	subPort, _ := ss.GetSubPort()
	subListen, _ := ss.GetSubListen()
	enabled, _ := ss.GetSubEnable()
	sub := sslCertificateRef{kind: SSLConsumerSub, name: "Subscription", cert: sslLocalPath(subCert), key: sslLocalPath(subKey)}
	if enabled {
		sub.endpoints = localSSLEndpoints(subListen, subPort, subDomain)
	}
	refs = append(refs, sub)

	inbounds, _ := (&InboundService{}).GetAllInbounds()
	for _, in := range inbounds {
		var settings struct {
			TLSUseFile      bool   `json:"tlsUseFile"`
			CertificateFile string `json:"certificateFile"`
			KeyFile         string `json:"keyFile"`
			Certificate     string `json:"certificate"`
			ServerCertFile  string `json:"serverCertFile"`
			ServerKeyFile   string `json:"serverKeyFile"`
			ServerCert      string `json:"serverCert"`
		}
		_ = json.Unmarshal([]byte(in.Settings), &settings)
		kind := string(in.Protocol)
		name := fmt.Sprintf("%s · %s (#%d)", kind, in.Remark, in.Id)
		var ref sslCertificateRef
		switch kind {
		case "ikev2", "ocserv", "sstp":
			ref = sslCertificateRef{kind: kind, name: name, inline: settings.Certificate}
			if settings.TLSUseFile {
				ref.cert, ref.key, ref.inline = sslLocalPath(settings.CertificateFile), sslLocalPath(settings.KeyFile), ""
			}
			if in.Enable && kind != "ikev2" {
				ref.endpoints = localSSLEndpoints(in.Listen, in.Port, "")
			}
		case "openvpn":
			ref = sslCertificateRef{kind: kind, name: name, inline: settings.ServerCert}
			if settings.TLSUseFile {
				ref.cert, ref.key, ref.inline = sslLocalPath(settings.ServerCertFile), sslLocalPath(settings.ServerKeyFile), ""
			}
		}
		if ref.cert != "" || ref.inline != "" {
			refs = append(refs, ref)
		}

		var stream struct {
			TLSSettings struct {
				ServerName   string `json:"serverName"`
				Certificates []struct {
					CertFile    string   `json:"certificateFile"`
					KeyFile     string   `json:"keyFile"`
					Certificate []string `json:"certificate"`
				} `json:"certificates"`
			} `json:"tlsSettings"`
		}
		if json.Unmarshal([]byte(in.StreamSettings), &stream) != nil {
			continue
		}
		for i, cert := range stream.TLSSettings.Certificates {
			ref := sslCertificateRef{kind: SSLConsumerXray, name: fmt.Sprintf("%s · TLS %d", name, i+1),
				cert: sslLocalPath(cert.CertFile), key: sslLocalPath(cert.KeyFile),
			}
			if ref.cert == "" {
				ref.inline = strings.Join(cert.Certificate, "\n")
			}
			if in.Enable {
				ref.endpoints = localSSLEndpoints(in.Listen, in.Port, stream.TLSSettings.ServerName)
			}
			if ref.cert != "" || ref.inline != "" {
				refs = append(refs, ref)
			}
		}
	}
	return refs
}

func sslLocalPath(path string) string {
	if path = strings.TrimSpace(path); path == "" {
		return ""
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	return path
}

func (s *sslInventorySnapshot) scanCertificateFiles() {
	roots := []string{filepath.Dir(DefaultSSLStoreRoot()), sslLegacyAcmeHome(), "/etc/letsencrypt/live",
		"/etc/nginx", "/etc/apache2", "/etc/httpd", "/etc/haproxy", "/etc/ssl",
		"/var/lib/caddy/.local/share/caddy/certificates"}
	const fileLimit = 1024
	visited := 0
	for _, root := range roots {
		if visited >= fileLimit {
			s.partial = true
			return
		}
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				if path != root {
					s.partial = true
				}
				return nil
			}
			if entry.IsDir() {
				if path == SSLProfilesRoot() || path != root && sslInsideManagedStore(path) ||
					path == "/etc/ssl/private" || path == "/etc/ssl/certs" {
					return filepath.SkipDir
				}
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".pem", ".crt", ".cer", ".cert", ".fullchain":
			default:
				return nil
			}
			if strings.Contains(strings.ToLower(entry.Name()), "privkey") ||
				strings.HasSuffix(strings.TrimSuffix(entry.Name(), filepath.Ext(path)), ".key") {
				return nil
			}
			visited++
			if visited > fileLimit {
				s.partial = true
				return filepath.SkipAll
			}
			s.addFile(path, probableSSLKey(path), false)
			return nil
		})
	}
}

func probableSSLKey(cert string) string {
	dir, name := filepath.Split(cert)
	switch {
	case name == "fullchain.pem", name == "cert.pem":
		return filepath.Join(dir, "privkey.pem")
	case name == "certificate.pem":
		return filepath.Join(dir, "private-key.pem")
	case name == "fullchain.cer":
		return filepath.Join(dir, strings.TrimSuffix(filepath.Base(filepath.Clean(dir)), "_ecc")+".key")
	default:
		return filepath.Join(dir, strings.TrimSuffix(name, filepath.Ext(name))+".key")
	}
}

func sslReadSmallFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > sslInventoryFileLimit {
		return nil, errors.New("expected a regular file within the certificate inventory size limit")
	}
	return os.ReadFile(path)
}

func (s *sslInventorySnapshot) addFile(path, key string, referenced bool) {
	if path == "" {
		return
	}
	if old, ok := s.materials[path]; ok && (old.key != "" || key == "") {
		return
	}
	pemBytes, err := sslReadSmallFile(path)
	if err != nil {
		return
	}
	cert, err := sslMaterialFromPEM(pemBytes)
	if err != nil || cert.leaf.IsCA && !referenced {
		return
	}
	if key != "" && !sslSameCertificatePath(path, key) && sslOnlyCertificatePEM(pemBytes) {
		if keyPEM, err := sslReadSmallFile(key); err == nil {
			if _, err := tls.X509KeyPair(pemBytes, keyPEM); err == nil {
				cert.info.KeyMatchesLeaf = true
				cert.key = key
			}
		}
	}
	s.materials[path] = cert
}

func sslOnlyCertificatePEM(data []byte) bool {
	for len(data) != 0 {
		block, remaining := pem.Decode(data)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return false
		}
		data = remaining
	}
	return true
}

func sslMaterialFromPEM(pemBytes []byte) (sslInventoryMaterial, error) {
	var cert sslInventoryMaterial
	info, err := describeChainPEM(pemBytes)
	if err != nil {
		return cert, err
	}
	for rest := pemBytes; len(rest) != 0; {
		block, next := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = next
		if block.Type != "CERTIFICATE" {
			continue
		}
		leaf, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return cert, err
		}
		return sslInventoryMaterial{digest: sslLeafDigest(leaf.Raw), leaf: leaf, info: info}, nil
	}
	return cert, errors.New("no certificate found")
}

func sslLeafDigest(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

func sslProbeName(host string) string {
	if host, _, err := net.SplitHostPort(host); err == nil {
		return sslProbeName(host)
	}
	return strings.Replace(strings.TrimSuffix(strings.TrimSpace(host), "."), "*.", "cert-check.", 1)
}

func localSSLEndpoints(address string, port int, name string) []sslEndpoint {
	if port <= 0 || port > 65535 {
		return nil
	}
	address = strings.Trim(strings.TrimSpace(address), "[]")
	switch address {
	case "", "*", "0.0.0.0":
		address = "127.0.0.1"
	case "::":
		address = "::1"
	}
	ip := net.ParseIP(address)
	if ip == nil || !isLocalSSLIP(ip) {
		return nil
	}
	return []sslEndpoint{{addr: net.JoinHostPort(ip.String(), strconv.Itoa(port)), host: sslProbeName(name)}}
}

func isLocalSSLIP(ip net.IP) bool {
	if ip.IsLoopback() {
		return true
	}
	addrs, _ := net.InterfaceAddrs()
	for _, addr := range addrs {
		if network, ok := addr.(*net.IPNet); ok && network.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// A local handshake reads public certificate metadata only. It also needs to
// identify self-signed, expired, and wrong-name certificates.
func readSSLPeer(ctx context.Context, endpoint sslEndpoint) (sslInventoryMaterial, error) {
	dialer := tls.Dialer{Config: &tls.Config{ServerName: endpoint.host, InsecureSkipVerify: true}}
	conn, err := dialer.DialContext(ctx, "tcp", endpoint.addr)
	if err != nil {
		return sslInventoryMaterial{}, err
	}
	defer conn.Close()
	chain := conn.(*tls.Conn).ConnectionState().PeerCertificates
	var data []byte
	for _, cert := range chain {
		data = append(data, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})...)
	}
	return sslMaterialFromPEM(data)
}

func probeSSLReferences(refs []sslCertificateRef) map[sslEndpoint]sslInventoryMaterial {
	result := make(map[sslEndpoint]sslInventoryMaterial)
	seen := make(map[sslEndpoint]bool)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	var lock sync.Mutex
	slots := make(chan struct{}, 10)
	for _, ref := range refs {
		for _, endpoint := range ref.endpoints {
			if seen[endpoint] {
				continue
			}
			seen[endpoint] = true
			workers.Go(func() {
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-slots }()
				cert, err := readSSLPeer(ctx, endpoint)
				if err == nil {
					lock.Lock()
					result[endpoint] = cert
					lock.Unlock()
				}
			})
		}
	}
	workers.Wait()
	return result
}

func sslSameCertificatePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	a, errA := filepath.EvalSymlinks(a)
	b, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && a == b
}

func (s sslInventorySnapshot) uses(path, digest string) []SSLCertificateUse {
	var uses []SSLCertificateUse
	for _, ref := range s.refs {
		configured := sslSameCertificatePath(ref.cert, path)
		served, other := false, false
		for _, endpoint := range ref.endpoints {
			active := s.observed[endpoint].digest
			if active != "" {
				if active == digest {
					served = true
				} else {
					other = true
				}
			}
		}
		state := ""
		switch {
		case served:
			state = "serving"
		case configured && other:
			state = "pending"
		case configured:
			state = "configured"
		}
		if state != "" {
			uses = append(uses, SSLCertificateUse{Kind: ref.kind, Name: ref.name, State: state})
		}
	}
	return uses
}

func checkSSLProfileInventoryUsage(root string) error {
	snapshot := collectSSLInventory(nil, false)
	if snapshot.partial {
		return errors.New("some service certificate paths could not be checked; cannot remove this profile safely")
	}
	prefix := filepath.Clean(root) + string(filepath.Separator)
	for _, ref := range snapshot.refs {
		for _, path := range []string{ref.cert, ref.key} {
			real, _ := filepath.EvalSymlinks(path)
			if strings.HasPrefix(filepath.Clean(path), prefix) || strings.HasPrefix(real, prefix) {
				return fmt.Errorf("certificate is configured for %s", ref.name)
			}
		}
	}
	if len(snapshot.observed) == 0 {
		return nil
	}
	active := make(map[string]bool)
	for _, cert := range snapshot.observed {
		active[cert.digest] = true
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if entry.IsDir() || entry.Name() != sslCertFileName {
			return nil
		}
		if content, err := sslReadSmallFile(path); err == nil {
			if cert, err := sslMaterialFromPEM(content); err == nil && active[cert.digest] {
				return errors.New("a running service is still presenting a certificate from this profile")
			}
		}
		return nil
	})
}
