package service

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/op/go-logging"
)

func TestDeliveryTokenEncryption(t *testing.T) {
	key := bytes.Repeat([]byte{7},32)
	token := "123456789:abcdefghijklmnopqrstuvwxyzABCD"
	a, err := sealDeliveryToken(key,123456789,token)
	if err != nil { t.Fatal(err) }
	b, err := sealDeliveryToken(key,123456789,token)
	if err != nil || bytes.Equal(a,b) || bytes.Contains(a,[]byte(token)) { t.Fatal("unsafe encryption") }
	got, err := openDeliveryToken(key,123456789,a)
	if err != nil || got != token { t.Fatal("round-trip failed") }
	if _, err := openDeliveryToken(key,123456780,a); err == nil { t.Fatal("bot identity not authenticated") }
	a[len(a)-1] ^= 1
	if _, err := openDeliveryToken(key,123456789,a); err == nil { t.Fatal("tampering accepted") }
}

func TestDeliveryRecipient(t *testing.T) {
	for _, tc := range []struct { comment string; want int64 } {
		{"New account created by 1234567890 at 10-12-2026 20:14:24",1234567890},
		{"New account created by 2345678901 at 10-12-2026 20:14:24",2345678901},
		{"New account created by 0 at 10-12-2026 20:14:24",0},
		{"New account created by 1 at 99-12-2026 20:14:24",0},
		{"prefix New account created by 123 at 10-12-2026 20:14:24",0},
		{"New account created by 123 at 10-12-2026 20:14:24 suffix",0},
		{"",0},
	} {
		got, ok := deliveryRecipient(tc.comment)
		if (tc.want > 0) != ok || (ok && got != tc.want) { t.Fatalf("unexpected parsing of %q",tc.comment) }
	}
}

func TestDeliveryEnqueueIdentifiesEachCustomer(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(),"delivery.db")); err != nil { t.Fatal(err) }
	db := database.GetDB()
	const actor = 1
	in := model.Inbound{UserId:actor,Protocol:model.OPENVPN,Port:1194,Enable:true,Tag:"delivery-test"}
	clients := []model.Client{
		{Email:"alice",ID:"login-a",Password:"pass-a",Enable:true,SubID:"unique-a",Comment:"New account created by 1234567890 at 10-12-2026 20:14:24"},
		{Email:"bob",ID:"login-b",Password:"pass-b",Enable:true,SubID:"unique-b",Comment:"New account created by 2345678901 at 10-12-2026 20:14:24"},
	}
	encode := func(cs []model.Client) string {
		b,err := json.Marshal(map[string]any{"clients":cs})
		if err != nil { t.Fatal(err) }
		return string(b)
	}
	in.Settings = encode(clients)
	if err := db.Create(&in).Error; err != nil { t.Fatal(err) }
	if err := db.Create(&model.DeliveryBinding{ActorID:actor,InboundID:in.Id,BotID:100,Host:"vpn.example",Transport:"tcp",Revision:"test-revision"}).Error; err != nil { t.Fatal(err) }
	for _, c := range clients {
		posted := &model.Inbound{Id:in.Id,Settings:encode([]model.Client{c})}
		EnqueueOpenVPNDelivery(actor+1,posted)
		EnqueueOpenVPNDelivery(actor,posted)
		EnqueueOpenVPNDelivery(actor,posted)
	}
	bad := clients[0]
	bad.Comment = clients[1].Comment
	EnqueueOpenVPNDelivery(actor,&model.Inbound{Id:in.Id,Settings:encode([]model.Client{bad})})
	var jobs []model.DeliveryJob
	if err := db.Order("email").Find(&jobs).Error; err != nil { t.Fatal(err) }
	if len(jobs)!=2 || jobs[0].Email!="alice" || jobs[0].Recipient!=1234567890 || jobs[1].Email!="bob" || jobs[1].Recipient!=2345678901 {
		t.Fatal("delivery did not preserve the customer identities or deduplicate")
	}
	var alerts int64
	if err := db.Model(&model.PanelAlert{}).Where("kind = ?","openvpn-delivery").Count(&alerts).Error; err != nil || alerts!=1 {
		t.Fatal("mismatched recipient was not alerted")
	}
}

func TestDeliveryBotJSONNeverContainsCiphertext(t *testing.T) {
	b, err := json.Marshal(model.DeliveryBot{ID:1,Username:"test",Description:"sample",Ciphertext:[]byte("hidden-token")})
	if err != nil || bytes.Contains(b,[]byte("ciphertext")) || bytes.Contains(b,[]byte("hidden-token")) { t.Fatal("secret field leaked") }
}
