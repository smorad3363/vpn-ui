package service

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	tu "github.com/mymmrac/telego/telegoutil"
)

const salesBotHelp = "/balance · /clients · /inbounds\n/create <name> <months> <inbound[,inbound]> [protocol=GB ...]\n/renew <name> <months> [protocol=GB ...]\n/config <name>\n/delete <name> (measured plans)"

func botSaleAmounts(args []string) (map[model.Protocol]int64, error) {
	out := map[model.Protocol]int64{}
	for _, arg := range args {
		name, value, found := strings.Cut(arg, "=")
		gb, err := strconv.Atoi(value)
		if !found || name == "" || err != nil || gb <= 0 || gb > 1000000 {
			return nil, fmt.Errorf("enter each volume as protocol=GB")
		}
		out[model.Protocol(name)] = int64(gb) * oneGB
	}
	return out, nil
}

func (t *Tgbot) answerManagedSales(chatId int64, user *model.User, messageId int, command string, args []string) bool {
	if chatId <= 0 || !user.Enable {
		return true
	}
	var sales SalesService
	var text strings.Builder
	send := func(err error) {
		if err != nil {
			t.SendMsgToTgbot(chatId, html.EscapeString(err.Error()))
		} else {
			t.SendMsgToTgbot(chatId, text.String())
		}
	}
	key := uuid.NewSHA1(uuid.NameSpaceOID, fmt.Appendf(nil, "sales-bot/%d/%d/%s", chatId, messageId, command)).String()
	switch command {
	case "start", "reseller", "help":
		t.SendMsgToTgbot(chatId, html.EscapeString(salesBotHelp))
	case "balance":
		wallets, err := sales.Wallets(user, user.Id)
		for _, wallet := range wallets {
			n := strconv.FormatInt(wallet.Balance, 10)
			if wallet.Unit == SalesBytes {
				n = formatResellerBytes(wallet.Balance)
			}
			fmt.Fprintf(&text, "%s · %s\n", html.EscapeString(wallet.Unit), n)
		}
		send(err)
	case "inbounds":
		products, err := sales.Products(user, user.Id)
		for _, p := range products {
			fmt.Fprintf(&text, "%d · %s · %s\n", p.InboundId, html.EscapeString(string(p.Protocol)), html.EscapeString(p.Remark))
		}
		send(err)
	case "clients":
		accounts, err := sales.Accounts(user, user.Id)
		for _, account := range accounts {
			fmt.Fprintf(&text, "%s · %s\n", html.EscapeString(account.Email), html.EscapeString(account.Status))
		}
		send(err)
	case "create":
		if len(args) < 3 {
			t.SendMsgToTgbot(chatId, html.EscapeString(salesBotHelp))
			return true
		}
		months, _ := strconv.Atoi(args[1])
		form := SalesForm{Key: key, Email: args[0], Months: months}
		for inbound := range strings.SplitSeq(args[2], ",") {
			id, _ := strconv.Atoi(inbound)
			form.Inbounds = append(form.Inbounds, id)
		}
		var err error
		form.Allocated, err = botSaleAmounts(args[3:])
		if err != nil {
			send(err)
			return true
		}
		quote, _, err := sales.Create(user, form)
		if err == nil {
			text.WriteString(quote.Status)
		}
		send(err)
	case "renew", "delete", "config":
		if len(args) == 0 || command == "renew" && len(args) < 2 {
			t.SendMsgToTgbot(chatId, html.EscapeString(salesBotHelp))
			return true
		}
		accounts, err := sales.Accounts(user, user.Id)
		if err != nil {
			send(err)
			return true
		}
		var accountId int
		for _, account := range accounts {
			if accountKey(account.Email) == accountKey(args[0]) {
				accountId = account.AccountId
				break
			}
		}
		if accountId == 0 {
			send(ErrSalesScope)
			return true
		}
		switch command {
		case "config":
			settings, _ := t.settingService.GetSubDomain()
			if settings == "" {
				settings, _ = t.settingService.GetWebDomain()
			}
			if settings == "" {
				settings = hostname
			}
			data, err := sales.ConfigArchive(user, accountId, settings)
			if err != nil {
				send(err)
				return true
			}
			tgBotMutex.Lock()
			client := bot
			tgBotMutex.Unlock()
			if client == nil {
				return true
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err = client.SendDocument(ctx, tu.Document(tu.ID(chatId), tu.File(recoveryNamedReader{Reader: bytes.NewReader(data), name: "configuration.zip"})))
			if err != nil {
				t.SendMsgToTgbot(chatId, "Configuration delivery failed.")
			}
		default:
			form := SalesServiceAction{Key: key, AccountId: accountId, Action: command}
			if command == "renew" {
				form.Months, _ = strconv.Atoi(args[1])
				form.Allocated, err = botSaleAmounts(args[2:])
				if err != nil {
					send(err)
					return true
				}
			}
			op, touched, err := sales.AccountAction(user, form)
			if err == nil {
				text.WriteString(op.Status)
				if len(touched) > 0 {
					t.xrayService.SetToNeedRestart()
				}
			}
			send(err)
		}
	default:
		t.SendMsgToTgbot(chatId, html.EscapeString(salesBotHelp))
	}
	return true
}
