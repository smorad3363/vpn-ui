package xray

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/xtls/xray-core/app/proxyman/command"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/proxy/socks"
)

// SyncSocksAccounts reconciles the actual live state, including after a partial
// failure. It never replaces an inbound or stops the core.
func (x *XrayAPI) SyncSocksAccounts(tag string, wanted map[string]string) error {
	if x.HandlerServiceClient == nil {
		return fmt.Errorf("Xray API not connected")
	}
	client := *x.HandlerServiceClient
	read := func() (map[string]string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		reply, err := client.GetInboundUsers(ctx, &command.GetInboundUserRequest{Tag: tag})
		if err != nil {
			return nil, err
		}
		actual := map[string]string{}
		for _, u := range reply.Users {
			if u == nil || u.Account == nil {
				return nil, fmt.Errorf("invalid SOCKS account reply")
			}
			instance, err := u.Account.GetInstance()
			if err != nil {
				return nil, err
			}
			a, ok := instance.(*socks.Account)
			if !ok || a.Username == "" || a.Username != u.Email {
				return nil, fmt.Errorf("unexpected SOCKS account reply")
			}
			actual[a.Username] = a.Password
		}
		return actual, nil
	}
	actual, err := read()
	if err != nil {
		return err
	}
	alter := func(op *serial.TypedMessage) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := client.AlterInbound(ctx, &command.AlterInboundRequest{Tag: tag, Operation: op})
		return err
	}
	for user := range actual {
		if _, ok := wanted[user]; !ok {
			if err := alter(serial.ToTypedMessage(&command.RemoveUserOperation{Email: user})); err != nil {
				return err
			}
		}
	}
	for user, pass := range wanted {
		if existing, ok := actual[user]; ok && existing == pass {
			continue
		}
		if err := alter(serial.ToTypedMessage(&command.AddUserOperation{User: &protocol.User{Email: user, Account: serial.ToTypedMessage(&socks.Account{Username: user, Password: pass})}})); err != nil {
			return err
		}
	}
	actual, err = read()
	if err != nil {
		return err
	}
	if !maps.Equal(actual, wanted) {
		return fmt.Errorf("SOCKS accounts did not converge")
	}
	return nil
}
