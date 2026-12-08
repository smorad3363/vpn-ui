package network

import "net"

// AutoHttpsListener wraps a net.Listener to provide automatic HTTPS redirection.
// It returns AutoHttpsConn connections that handle HTTP to HTTPS redirection.
type AutoHttpsListener struct {
	net.Listener
	httpsAuthority string
}

// NewAutoHttpsListener creates a new AutoHttpsListener that wraps the given listener.
// It enables automatic redirection of HTTP requests to HTTPS for all accepted connections.
func NewAutoHttpsListener(listener net.Listener) net.Listener {
	return NewAutoHttpsListenerForHost(listener, "")
}

// NewAutoHttpsListenerForHost directs plain HTTP clients that used an alternate
// hostname to the configured HTTPS host. Requests already using that host keep
// their original port, including when a reverse proxy publishes the listener.
func NewAutoHttpsListenerForHost(listener net.Listener, httpsAuthority string) net.Listener {
	return &AutoHttpsListener{
		Listener:       listener,
		httpsAuthority: httpsAuthority,
	}
}

// Accept implements the net.Listener Accept method.
// It accepts connections and wraps them with AutoHttpsConn for HTTPS redirection.
func (l *AutoHttpsListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return newAutoHttpsConn(conn, l.httpsAuthority), nil
}
