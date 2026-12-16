package socks

import (
	"context"
	"github.com/xtls/xray-core/common/errors"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/proxy"
	"github.com/xtls/xray-core/proxy/http"
	"google.golang.org/protobuf/proto"
)

// Publish immutable auth snapshots. An existing stream never loses its handler
// when another user's credentials change. New handshakes use the new snapshot,
// including the HTTP fallback, so the two auth paths cannot disagree.
type authSnapshot struct {
	config *ServerConfig
	http   *http.Server
}

var _ proxy.UserManager = (*Server)(nil)

func (s *Server) publishAuth(config *ServerConfig) error {
	hc := &http.ServerConfig{UserLevel: config.UserLevel}
	if config.AuthType == AuthType_PASSWORD {
		hc.Accounts = config.Accounts
	}
	h, err := http.NewServer(s.authContext, hc)
	if err != nil {
		return err
	}
	s.auth.Store(&authSnapshot{config: config, http: h})
	return nil
}
func (s *Server) AddUser(_ context.Context, u *protocol.MemoryUser) error {
	if u == nil {
		return errors.New("missing SOCKS account")
	}
	a, ok := u.Account.(*Account)
	if !ok || a.Username == "" || a.Password == "" || u.Email != a.Username {
		return errors.New("invalid SOCKS account identity")
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	c := s.auth.Load().config
	if c.AuthType != AuthType_PASSWORD {
		return errors.New("SOCKS password authentication is not enabled")
	}
	next := proto.Clone(c).(*ServerConfig)
	if next.Accounts == nil {
		next.Accounts = map[string]string{}
	}
	next.Accounts[a.Username] = a.Password
	return s.publishAuth(next)
}
func (s *Server) RemoveUser(_ context.Context, email string) error {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	c := s.auth.Load().config
	if c.AuthType != AuthType_PASSWORD {
		return errors.New("SOCKS password authentication is not enabled")
	}
	if _, ok := c.Accounts[email]; !ok {
		return nil
	}
	next := proto.Clone(c).(*ServerConfig)
	delete(next.Accounts, email)
	return s.publishAuth(next)
}
func (s *Server) GetUser(_ context.Context, email string) *protocol.MemoryUser {
	c := s.auth.Load().config
	pass, ok := c.Accounts[email]
	if !ok {
		return nil
	}
	return &protocol.MemoryUser{Email: email, Level: c.UserLevel, Account: &Account{Username: email, Password: pass}}
}
func (s *Server) GetUsers(_ context.Context) []*protocol.MemoryUser {
	c := s.auth.Load().config
	out := make([]*protocol.MemoryUser, 0, len(c.Accounts))
	for user, pass := range c.Accounts {
		out = append(out, &protocol.MemoryUser{Email: user, Level: c.UserLevel, Account: &Account{Username: user, Password: pass}})
	}
	return out
}
func (s *Server) GetUsersCount(_ context.Context) int64 {
	return int64(len(s.auth.Load().config.Accounts))
}
