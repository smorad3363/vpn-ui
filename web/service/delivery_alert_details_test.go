package service

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/op/go-logging"
)

func TestDeliveryAlertDetailsExactIdentity(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(), "details.db")); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	client := model.Client{Email: "alice", ID: "login", Password: "secret-pass", SubID: "subsecret", Enable: true, Comment: "New account created by 1234567890 at 10-12-2026 20:14:24"}
	raw, _ := json.Marshal(map[string]any{"clients": []model.Client{client}})
	in := model.Inbound{UserId: 1, Protocol: model.OPENVPN, Port: 1194, Enable: true, Tag: "details", Settings: string(raw)}
	acct := model.Account{Email: "alice"}
	for _, v := range []any{&in, &acct, &model.DeliveryBot{ID: 100, Username: "CorrectBot", Ciphertext: []byte("token-secret")}, &model.DeliveryBot{ID: 200, Username: "WrongBot"}} {
		if err := db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	binding := model.DeliveryBinding{ActorID: 1, InboundID: in.Id, BotID: 100, Domain: "a.example", Revision: "r1", Transport: "tcp"}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 64)
	j := model.DeliveryJob{ID: id, ActorID: 1, InboundID: in.Id, BotID: 100, BindingRevision: "r1", Email: "alice", Recipient: 1234567890, Identity: deliveryIdentity(client), RequestHost: "a.example", State: "failed", Reason: "chat not found", Transport: "tcp"}
	if err := db.Create(&j).Error; err != nil {
		t.Fatal(err)
	}
	key := "openvpn-delivery/" + id
	alerts := []model.PanelAlert{{Key: key, Kind: "openvpn-delivery"}, {Key: "openvpn-delivery/" + id[:12], Kind: "openvpn-delivery"}, {Key: "openvpn-delivery/" + strings.Repeat("b", 64), Kind: "openvpn-delivery"}, {Key: "other/" + id, Kind: "wallet"}}
	rows, err := DeliveryAlertDetails(db, alerts)
	if err != nil {
		t.Fatal(err)
	}
	d := rows[key]
	if len(rows) != 1 || d.AccountID != acct.Id || d.BotUsername != "CorrectBot" || d.Recipient != "1234567890" || !d.Retryable {
		t.Fatalf("wrong details %+v", rows)
	}
	b, _ := json.Marshal(rows)
	for _, secret := range []string{"secret-pass", "subsecret", "token-secret", j.Identity, "r1"} {
		if strings.Contains(string(b), secret) {
			t.Fatal("secret leaked")
		}
	}
	if err := db.Model(&binding).Update("revision", "changed").Error; err != nil {
		t.Fatal(err)
	}
	rows, err = DeliveryAlertDetails(db, alerts)
	if err != nil || rows[key].Retryable {
		t.Fatal("stale route retry allowed", err)
	}
	if err := db.Model(&j).Update("identity", "replaced").Error; err != nil {
		t.Fatal(err)
	}
	rows, err = DeliveryAlertDetails(db, alerts)
	if err != nil || rows[key].AccountID != 0 || rows[key].Retryable {
		t.Fatal("replacement account linked", err)
	}
}
