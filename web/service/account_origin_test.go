package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestAccountSalesOriginAndFilter(t *testing.T) {
	svc := newAccountsDB(t)
	db := database.GetDB()
	create := func(v any) {
		t.Helper()
		if err := db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	const comment = "New account created by 1234567890 at 15-12-2026 04:50:04"
	now := time.Now().UnixMilli()
	create(&model.DeliveryBot{ID: 100, Username: "JavaherTest"})
	create(&model.DeliveryBot{ID: 200, Username: "UmbrellaTest"})
	create(&model.DeliveryBinding{ActorID: 1, InboundID: 1, BotID: 100, Domain: "a.example.org", Revision: "a"})
	create(&model.DeliveryBinding{ActorID: 1, InboundID: 1, BotID: 200, Domain: "b.example.org", Revision: "b", Disabled: true})
	rows := []model.Account{
		{Email: "a", SubID: "sub-a", Comment: comment, CreatedAt: now, Enable: true},
		{Email: "b", SubID: "sub-b", Comment: comment, CreatedAt: now + 1, Enable: true},
		{Email: "old", SubID: "sub-old", Comment: comment, CreatedAt: now - 60000, Enable: true},
		{Email: "unknown", SubID: "sub-u", Comment: comment, CreatedAt: now + 2, Enable: true},
	}
	for i := range rows {
		create(&rows[i])
	}
	post := func(a model.Account, host string, actor int) {
		b, _ := json.Marshal(map[string]any{"clients": []model.Client{{Email: a.Email, SubID: a.SubID, Comment: a.Comment}}})
		RecordAccountSalesOrigin(actor, &model.Inbound{Id: 1, Settings: string(b)}, host, now)
	}
	post(rows[0], "A.EXAMPLE.ORG:443", 1)
	post(rows[1], "b.example.org", 1) // even if file delivery is disabled
	post(rows[2], "a.example.org", 1) // cannot reattribute existing account
	post(rows[3], "unmapped.example.org", 1)
	post(rows[3], "a.example.org", 2) // wrong actor
	post(rows[0], "b.example.org", 1) // cannot overwrite origin
	admin := &model.User{Id: 1, IsSuperAdmin: true}
	for _, f := range []struct {
		key   string
		total int
		email string
		bot   string
	}{
		{"", 4, "unknown", ""}, {"100", 1, "a", "JavaherTest"}, {"200", 1, "b", "UmbrellaTest"}, {"unknown", 2, "unknown", ""},
	} {
		got, err := svc.ListAccounts(admin, 1, 1, "", AccountSortNewest, f.key)
		if err != nil {
			t.Fatal(err)
		}
		if got.Total != f.total || len(got.Rows) != 1 || got.Rows[0].Email != f.email || got.Rows[0].OriginBot != f.bot || len(got.Origins) != 2 {
			t.Fatalf("filter %s: %+v", f.key, got)
		}
	}
}
