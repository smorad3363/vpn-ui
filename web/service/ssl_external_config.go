package service

import (
	"bufio"
	"path/filepath"
	"strings"
)

// Configuration references also protect a managed file against removal when a
// separate web server reads it. Only nginx has a tested apply and reload path.
func otherSSLReferences() []sslCertificateRef {
	var refs []sslCertificateRef
	locations := []struct {
		kind  string
		paths []string
	}{
		{"Apache", []string{"/etc/apache2/apache2.conf", "/etc/apache2/sites-enabled/*.conf", "/etc/apache2/conf-enabled/*.conf",
			"/etc/httpd/conf/httpd.conf", "/etc/httpd/conf.d/*.conf"}},
		{"HAProxy", []string{"/etc/haproxy/haproxy.cfg", "/etc/haproxy/conf.d/*.cfg"}},
		{"Caddy", []string{"/etc/caddy/Caddyfile", "/etc/caddy/conf.d/*"}},
	}
	for _, location := range locations {
		for _, pattern := range location.paths {
			paths, _ := filepath.Glob(pattern)
			for _, path := range paths {
				if data, err := sslReadSmallFile(path); err == nil {
					refs = append(refs, externalSSLFileReferences(location.kind, path, string(data))...)
				}
			}
		}
	}
	return refs
}

func externalSSLFileReferences(kind, source, data string) []sslCertificateRef {
	var results []sslCertificateRef
	label := kind + " · " + filepath.Base(source)
	add := func(cert, key string) {
		if cert == "" || !filepath.IsAbs(cert) || strings.ContainsAny(cert+key, "$\x00") {
			return
		}
		results = append(results, sslCertificateRef{kind: kind, name: label, cert: sslLocalPath(cert), key: sslLocalPath(key)})
	}

	var apacheCert string
	lines := bufio.NewScanner(strings.NewReader(data))
	for lines.Scan() {
		tokens, err := tokenizeNginxSSL([]byte(lines.Text()), source)
		if err != nil || len(tokens) < 2 {
			continue
		}
		switch kind {
		case "Apache":
			switch strings.ToLower(tokens[0].value) {
			case "sslcertificatefile":
				if apacheCert != "" {
					add(apacheCert, "")
				}
				apacheCert = tokens[1].value
			case "sslcertificatekeyfile":
				add(apacheCert, tokens[1].value)
				apacheCert = ""
			}
		case "HAProxy":
			if tokens[0].value != "bind" {
				continue
			}
			for i := 1; i+1 < len(tokens); i++ {
				if tokens[i].value == "crt" {
					add(tokens[i+1].value, "")
				}
			}
		case "Caddy":
			if tokens[0].value == "tls" && len(tokens) == 3 {
				add(tokens[1].value, tokens[2].value)
			}
		}
	}
	if apacheCert != "" {
		add(apacheCert, "")
	}
	return results
}
