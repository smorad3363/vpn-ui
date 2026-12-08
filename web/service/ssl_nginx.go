package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const SSLConsumerNginx = "nginx"

type sslNginxInstance struct {
	pid                int
	executable, config string
	prefix             string
	canReload          bool
}

type sslNginxToken struct {
	value, file string
	start, end  int
	delimiter   byte
}

type sslNginxNode struct {
	name     string
	args     []sslNginxToken
	children []sslNginxNode
}

type sslNginxSite struct {
	instance          sslNginxInstance
	id, name          string
	certPath, keyPath string
	cert, key         sslNginxToken
	names             []string
	endpoints         []sslEndpoint
	editable          bool
}

func nginxSSLInstance(pid int) (sslNginxInstance, bool) {
	root := filepath.Join("/proc", strconv.Itoa(pid))
	raw, err := os.ReadFile(filepath.Join(root, "cmdline"))
	if err != nil {
		return sslNginxInstance{}, false
	}
	title, _, _ := strings.Cut(string(raw), "\x00")
	const master = "nginx: master process "
	if !strings.HasPrefix(title, master) {
		return sslNginxInstance{}, false
	}
	executable, err := os.Readlink(filepath.Join(root, "exe"))
	if err != nil || !filepath.IsAbs(executable) || !strings.HasPrefix(filepath.Base(executable), "nginx") {
		return sslNginxInstance{}, false
	}

	instance := sslNginxInstance{pid: pid, executable: executable, config: "/etc/nginx/nginx.conf"}
	if info, err := os.Stat(root); err == nil {
		stat, ok := info.Sys().(*syscall.Stat_t)
		instance.canReload = ok && stat.Uid == 0 &&
			sslSameFile(root+"/root", "/proc/self/root") && sslSameFile(root+"/ns/net", "/proc/self/ns/net")
	}
	args := strings.Fields(strings.TrimPrefix(title, master))
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "-c" || args[i] == "-p":
			if i+1 == len(args) {
				return sslNginxInstance{}, false
			}
			flag := args[i]
			i++
			if flag == "-c" {
				instance.config = args[i]
			} else {
				instance.prefix = args[i]
			}
		case strings.HasPrefix(args[i], "-c"):
			instance.config = strings.TrimPrefix(args[i], "-c")
		case strings.HasPrefix(args[i], "-p"):
			instance.prefix = strings.TrimPrefix(args[i], "-p")
		}
	}
	if !filepath.IsAbs(instance.config) {
		if !filepath.IsAbs(instance.prefix) {
			return sslNginxInstance{}, false
		}
		instance.config = filepath.Join(instance.prefix, instance.config)
	}
	if instance.prefix != "" && !filepath.IsAbs(instance.prefix) {
		instance.canReload = false
	}
	return instance, true
}

func sslSameFile(path, other string) bool {
	a, errA := os.Stat(path)
	b, errB := os.Stat(other)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func discoverNginxSSL() ([]sslNginxSite, bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, true
	}

	var instances []sslNginxInstance
	configs := map[string]bool{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if instance, ok := nginxSSLInstance(pid); ok {
			instances = append(instances, instance)
			configs[instance.config] = true
		}
	}
	const standard = "/etc/nginx/nginx.conf"
	if !configs[standard] && pathExists(standard) {
		instances = append(instances, sslNginxInstance{config: standard})
	}

	var sites []sslNginxSite
	partial := false
	for _, instance := range instances {
		found, err := readNginxSSLSites(instance)
		if err != nil {
			partial = true
			continue
		}
		sites = append(sites, found...)
	}
	// A shared include or inherited directive can affect several virtual hosts.
	// Keep it visible but require a deliberate configuration change outside this action.
	references := make(map[string]int)
	for _, site := range sites {
		references[site.binding()]++
	}
	for i := range sites {
		sites[i].editable = sites[i].editable && references[sites[i].binding()] == 1
	}
	return sites, partial
}

func tokenizeNginxSSL(data []byte, file string) ([]sslNginxToken, error) {
	var result []sslNginxToken
	for i := 0; i < len(data); {
		if strings.ContainsRune(" \r\n\t", rune(data[i])) {
			i++
			continue
		}
		if data[i] == '#' {
			for i < len(data) && data[i] != '\n' {
				i++
			}
			continue
		}
		start := i
		if strings.ContainsRune(";{}", rune(data[i])) {
			i++
			result = append(result, sslNginxToken{value: string(data[start:i]), file: file, start: start, end: i, delimiter: data[start]})
			continue
		}
		var word strings.Builder
		var quote byte
		for i < len(data) {
			c := data[i]
			if quote == 0 && strings.ContainsRune(" \r\n\t;{}", rune(c)) {
				// Nginx accepts ${name} inside an unquoted argument.
				if c == '{' && i > start && data[i-1] == '$' {
					j := bytes.IndexByte(data[i:], '}')
					if j >= 0 {
						word.Write(data[i : i+j+1])
						i += j + 1
						continue
					}
				}
				break
			}
			i++
			switch {
			case c == '\\' && i < len(data):
				word.WriteByte(data[i])
				i++
			case quote == c:
				quote = 0
			case quote == 0 && (c == '\'' || c == '"'):
				quote = c
			default:
				word.WriteByte(c)
			}
		}
		if quote != 0 {
			return nil, errors.New("unclosed quote in nginx configuration")
		}
		result = append(result, sslNginxToken{value: word.String(), file: file, start: start, end: i})
	}
	return result, nil
}

type nginxSSLParser struct {
	confDir string
	loaded  int
	bytes   int
	trusted bool
	stack   map[string]bool
}

func (p *nginxSSLParser) read(path string, depth int) ([]sslNginxNode, error) {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	if depth > 32 || p.loaded >= 128 || p.stack[canonical] {
		return nil, errors.New("nginx configuration nesting or file limit reached")
	}
	p.loaded++
	p.stack[canonical] = true
	defer delete(p.stack, canonical)
	data, err := sslReadSmallFile(canonical)
	if err != nil {
		return nil, err
	}
	p.trusted = p.trusted && sslTrustedRootFile(canonical)
	p.bytes += len(data)
	if p.bytes > 4<<20 {
		return nil, errors.New("nginx configuration size limit reached")
	}
	tokens, err := tokenizeNginxSSL(data, canonical)
	if err != nil {
		return nil, err
	}
	nodes, remaining, err := p.parse(tokens, false, depth)
	if len(remaining) != 0 && err == nil {
		err = errors.New("unexpected end of nginx configuration")
	}
	return nodes, err
}

func (p *nginxSSLParser) parse(tokens []sslNginxToken, inBlock bool, depth int) ([]sslNginxNode, []sslNginxToken, error) {
	if depth > 32 {
		return nil, nil, errors.New("nginx configuration nesting limit reached")
	}
	var result []sslNginxNode
	for len(tokens) != 0 {
		end := 0
		for end < len(tokens) && tokens[end].delimiter == 0 {
			end++
		}
		if end == len(tokens) || end == 0 && (tokens[0].delimiter != '}' || !inBlock) {
			return nil, nil, errors.New("incomplete nginx directive")
		}
		if end == 0 {
			return result, tokens[1:], nil
		}
		node := sslNginxNode{name: tokens[0].value, args: tokens[1:end]}
		delimiter := tokens[end].delimiter
		tokens = tokens[end+1:]
		switch delimiter {
		case '{':
			var err error
			node.children, tokens, err = p.parse(tokens, true, depth+1)
			if err != nil {
				return nil, nil, err
			}
		case '}':
			return nil, nil, errors.New("nginx directive has no terminator")
		}
		if node.name != "include" {
			result = append(result, node)
			continue
		}
		if len(node.args) != 1 {
			return nil, nil, errors.New("unexpected nginx include directive")
		}
		path := node.args[0].value
		if !filepath.IsAbs(path) {
			path = filepath.Join(p.confDir, path)
		}
		paths, err := filepath.Glob(path)
		if err != nil {
			return nil, nil, err
		}
		if len(paths) == 0 && !strings.ContainsAny(path, "*?[") {
			return nil, nil, errors.New("nginx include is unavailable")
		}
		for _, path := range paths {
			nodes, err := p.read(path, depth+1)
			if err != nil {
				return nil, nil, err
			}
			result = append(result, nodes...)
		}
	}
	if inBlock {
		return nil, nil, errors.New("unclosed nginx block")
	}
	return result, nil, nil
}

func readNginxSSLSites(instance sslNginxInstance) ([]sslNginxSite, error) {
	nodes, trusted, err := readNginxSSLConfig(instance.config)
	if err != nil {
		return nil, err
	}
	instance.canReload = instance.canReload && trusted
	var sites []sslNginxSite
	for _, block := range nodes {
		if block.name == "http" || block.name == "stream" {
			sites = append(sites, nginxSSLBlockSites(instance, block.children)...)
		}
	}
	return sites, nil
}

func readNginxSSLConfig(path string) ([]sslNginxNode, bool, error) {
	parser := nginxSSLParser{confDir: filepath.Dir(path), trusted: true, stack: make(map[string]bool)}
	nodes, err := parser.read(path, 0)
	return nodes, parser.trusted, err
}

func nginxSSLBlockSites(instance sslNginxInstance, nodes []sslNginxNode) []sslNginxSite {
	inheritedCerts, inheritedKeys := nginxSSLPairTokens(nodes)
	var sites []sslNginxSite
	for _, node := range nodes {
		if node.name != "server" {
			continue
		}
		certs, keys := nginxSSLPairTokens(node.children)
		localPair := len(certs) == 1 && len(keys) == 1
		if len(certs) == 0 {
			certs = inheritedCerts
		}
		if len(keys) == 0 {
			keys = inheritedKeys
		}
		names, endpoints, static := nginxSSLAddresses(node.children)
		label := strings.Join(names, ", ")
		if label == "" {
			label = filepath.Base(instance.config)
		}
		if len(endpoints) > 0 {
			label += " · " + endpoints[0].addr
		}
		for i, cert := range certs {
			path := nginxSSLPath(instance.config, cert.value)
			if path == "" {
				continue
			}
			var key sslNginxToken
			if i < len(keys) {
				key = keys[i]
			}
			site := sslNginxSite{
				instance: instance, name: "Nginx · " + label, names: names, endpoints: endpoints,
				cert: cert, key: key, certPath: path, keyPath: nginxSSLPath(instance.config, key.value),
			}
			site.id = sslInventoryID(strconv.Itoa(instance.pid), site.binding()+site.name)
			site.editable = instance.canReload && localPair && cert.file == key.file &&
				static && len(names) != 0 && len(endpoints) != 0 && site.keyPath != ""
			sites = append(sites, site)
		}
	}
	return sites
}

func (s sslNginxSite) binding() string {
	return fmt.Sprintf("%s:%d|%s:%d", s.cert.file, s.cert.start, s.key.file, s.key.start)
}

func nginxSSLPairTokens(nodes []sslNginxNode) (certs, keys []sslNginxToken) {
	for _, node := range nodes {
		if len(node.args) != 1 {
			continue
		}
		switch node.name {
		case "ssl_certificate":
			certs = append(certs, node.args[0])
		case "ssl_certificate_key":
			keys = append(keys, node.args[0])
		}
	}
	return certs, keys
}

func nginxSSLPath(conf, path string) string {
	if path == "" || strings.ContainsAny(path, "$\x00") || strings.HasPrefix(path, "data:") || strings.HasPrefix(path, "engine:") {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(conf), path)
	}
	return filepath.Clean(path)
}

func nginxSSLAddresses(nodes []sslNginxNode) ([]string, []sslEndpoint, bool) {
	var names []string
	var listens []string
	static := true
	for _, node := range nodes {
		switch node.name {
		case "server_name":
			for _, arg := range node.args {
				name := arg.value
				if strings.HasPrefix(name, "~") || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "$_*") {
					static = false
					if strings.HasPrefix(name, "*.") {
						names = append(names, sslProbeName(name))
					}
					continue
				}
				if name != "" {
					names = append(names, sslProbeName(name))
				}
			}
		case "listen":
			var ssl, quic bool
			for _, arg := range node.args {
				ssl = ssl || arg.value == "ssl"
				quic = quic || arg.value == "quic"
			}
			if ssl && !quic && len(node.args) != 0 {
				listens = append(listens, node.args[0].value)
			}
		}
	}
	probeNames := names
	if len(probeNames) == 0 {
		probeNames = []string{""}
	}
	var endpoints []sslEndpoint
	for _, listen := range listens {
		addr, port, err := net.SplitHostPort(listen)
		if err != nil {
			if _, err := strconv.Atoi(listen); err == nil {
				addr, port = "", listen
			} else {
				continue
			}
		}
		p, _ := strconv.Atoi(port)
		for _, name := range probeNames {
			endpoints = append(endpoints, localSSLEndpoints(addr, p, name)...)
		}
	}
	return names, endpoints, static
}

func nginxCheckSSLConfig(s sslNginxInstance) error {
	if !s.canReload || !sslTrustedRootFile(s.executable) || !sslTrustedRootFile(s.config) {
		return errors.New("cannot verify the running nginx executable")
	}
	if _, trusted, err := readNginxSSLConfig(s.config); err != nil || !trusted {
		return errors.New("cannot verify ownership of nginx's configuration")
	}
	args := []string{"-t", "-c", s.config}
	if s.prefix != "" {
		args = append(args, "-p", s.prefix)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, s.executable, args...).Run(); err != nil {
		return fmt.Errorf("nginx configuration test failed: %w", err)
	}
	return nil
}

func sslTrustedRootFile(path string) bool {
	path, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return false
	}
	for dir := filepath.Dir(path); dir != "/"; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err != nil {
			return false
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0 {
			return false
		}
	}
	return true
}

func nginxReloadSSL(s sslNginxInstance) error {
	current, ok := nginxSSLInstance(s.pid)
	if !ok || current != s {
		return errors.New("nginx restarted while its certificate was being changed")
	}
	return syscall.Kill(s.pid, syscall.SIGHUP)
}

func (s *SSLService) ApplyInventoryNginx(profile, target string) error {
	sslInventoryMu.Lock()
	defer sslInventoryMu.Unlock()

	_, root, err := sslResolveProfile(profile)
	if err != nil {
		return err
	}
	store, err := OpenSSLStore(root)
	if err != nil {
		return err
	}
	pair, err := sslValidatePair(store.ActiveCertPath(), store.ActiveKeyPath())
	if err != nil {
		return err
	}
	if now := time.Now(); !now.Before(pair.Leaf.NotAfter) || now.Before(pair.Leaf.NotBefore) {
		return errors.New("the certificate is outside its validity period")
	}

	sites, _ := discoverNginxSSL()
	for _, site := range sites {
		if site.id != target || !site.editable {
			continue
		}
		for _, name := range site.names {
			if err := pair.Leaf.VerifyHostname(name); err != nil {
				return fmt.Errorf("certificate does not cover nginx name %s", name)
			}
		}
		return applyNginxSSLPair(site, store.ActiveCertPath(), store.ActiveKeyPath(), sslLeafDigest(pair.Leaf.Raw))
	}
	return errors.New("selected nginx site is unavailable or its certificate configuration changed")
}

func applyNginxSSLPair(site sslNginxSite, cert, key, fingerprint string) error {
	if !sslTrustedRootFile(site.cert.file) {
		return errors.New("cannot verify ownership of nginx's certificate configuration file")
	}
	before, err := sslReadSmallFile(site.cert.file)
	if err != nil {
		return err
	}
	if strings.ContainsAny(cert+key, "$\r\n\x00") {
		return errors.New("certificate paths are not valid for a static nginx directive")
	}
	after, err := replaceNginxSSLPair(before, site.cert, site.key, cert, key)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, err = readSSLPeer(ctx, site.endpoints[0])
	cancel()
	if err != nil {
		return errors.New("unable to verify the current nginx TLS listener")
	}
	if err := writeNginxSSLConfig(site.cert.file, before, after); err != nil {
		return err
	}
	err = nginxCheckSSLConfig(site.instance)
	if err == nil {
		err = nginxReloadSSL(site.instance)
		if err == nil {
			err = verifyNginxSSLEndpoints(site.endpoints, fingerprint)
		}
	}
	if err != nil {
		rollbackErr := writeNginxSSLConfig(site.cert.file, after, before)
		if rollbackErr == nil {
			rollbackErr = nginxReloadSSL(site.instance)
		}
		return errors.Join(err, rollbackErr)
	}
	return nil
}

func replaceNginxSSLPair(before []byte, certToken, keyToken sslNginxToken, cert, key string) ([]byte, error) {
	first, second := certToken, keyToken
	if first.start > second.start {
		first, second, cert, key = second, first, key, cert
	}
	if first.start < 0 || first.end > second.start || second.end > len(before) {
		return nil, errors.New("nginx configuration changed while applying the certificate")
	}
	for _, t := range []sslNginxToken{first, second} {
		tokens, err := tokenizeNginxSSL(before[t.start:t.end], t.file)
		if err != nil || len(tokens) != 1 || tokens[0].value != t.value {
			return nil, errors.New("nginx certificate paths changed before applying the profile")
		}
	}
	var updated bytes.Buffer
	updated.Write(before[:first.start])
	updated.WriteString(strconv.Quote(cert))
	updated.Write(before[first.end:second.start])
	updated.WriteString(strconv.Quote(key))
	updated.Write(before[second.end:])
	return updated.Bytes(), nil
}

func writeNginxSSLConfig(path string, expected, updated []byte) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("nginx configuration file is unavailable")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return errors.New("nginx configuration ownership changed")
	}

	file, err := os.CreateTemp(filepath.Dir(path), ".vpnui-certificate-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(updated); err == nil {
		err = file.Chown(int(stat.Uid), int(stat.Gid))
	}
	if err == nil {
		err = file.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	current, err := sslReadSmallFile(path)
	if err != nil || !bytes.Equal(current, expected) {
		return errors.New("nginx configuration was edited concurrently")
	}
	return os.Rename(file.Name(), path)
}

func verifyNginxSSLEndpoints(endpoints []sslEndpoint, fingerprint string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		matched := true
		for _, endpoint := range endpoints {
			probe, stop := context.WithTimeout(ctx, time.Second)
			cert, err := readSSLPeer(probe, endpoint)
			stop()
			if err != nil || cert.digest != fingerprint {
				matched = false
				break
			}
		}
		if matched {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("nginx did not present the selected certificate after reload")
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func nginxSSLInstancesUsing(certPath string) []sslNginxInstance {
	sites, _ := discoverNginxSSL()
	var instances []sslNginxInstance
	seen := map[int]bool{}
	for _, site := range sites {
		instance := site.instance
		if instance.canReload && instance.pid > 0 && !seen[instance.pid] && filepath.Clean(site.certPath) == filepath.Clean(certPath) {
			seen[instance.pid] = true
			instances = append(instances, instance)
		}
	}
	return instances
}
