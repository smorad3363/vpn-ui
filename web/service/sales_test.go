package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func salesFixture(t *testing.T, mode string, initial map[string]int64) (model.User, model.User, []int) {
	t.Helper()
	newAdminDB(t)
	db := database.GetDB()
	var root, operator model.User
	if err := db.Take(&root, "is_super_admin = ?", true).Error; err != nil {
		t.Fatal(err)
	}
	specs := []model.Protocol{model.SSH, model.OPENVPN, model.WGC, model.L2TP}
	var ids []int
	var grants []SalesGrant
	for i, protocol := range specs {
		inbound := seedMembershipInbound(t, 18770+i, protocol, []map[string]any{})
		if err := db.Model(inbound).Updates(map[string]any{"enable": true, "settings": `{"clients":[],"userLimit":1}`}).Error; err != nil {
			t.Fatal(err)
		}
		ids = append(ids, inbound.Id)
		grants = append(grants, SalesGrant{InboundId: inbound.Id, Host: "edge.example.org"})
	}
	sales := SalesService{}
	id, err := sales.SaveProfile(&root, SalesProfileForm{
		Username: "seller", Password: "only-a-test-fixture", Enable: true,
		Mode: mode, Terms: 7, Initial: initial, Grants: grants,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Take(&operator, id).Error; err != nil {
		t.Fatal(err)
	}
	return root, operator, ids
}

func makeSale(t *testing.T, actor model.User, form SalesForm) *model.SalesOperation {
	t.Helper()
	if form.Key == "" {
		form.Key = uuid.NewString()
	}
	var sales SalesService
	op, _, err := sales.Create(&actor, form)
	if err != nil {
		t.Fatal(err)
	}
	if err := sales.ActivateSale(op.AccountId); err != nil {
		t.Fatal(err)
	}
	if _, err := sales.CompleteSale(op.AccountId, true); err != nil {
		t.Fatal(err)
	}
	return op
}

func checkBalance(t *testing.T, user int, unit string, expected int64) {
	t.Helper()
	wallet, err := loadSalesWallet(database.GetDB(), user, unit)
	if err != nil || wallet.Balance != expected {
		t.Fatalf("balance for %s: got %d, want %d, err=%v", unit, wallet.Balance, expected, err)
	}
}

func TestSalesConcurrentLastCreditAndRepeat(t *testing.T) {
	_, seller, ids := salesFixture(t, SalesAccounts, map[string]int64{"ssh": 1})
	var sales SalesService
	var wg sync.WaitGroup
	type outcome struct {
		form SalesForm
		op   *model.SalesOperation
		err  error
	}
	out := make(chan outcome, 8)
	for i := 0; i < cap(out); i++ {
		form := SalesForm{Key: uuid.NewString(), Email: fmt.Sprintf("customer%d", i), Months: 1, Inbounds: ids[:1]}
		wg.Go(func() {
			op, _, err := sales.Create(&seller, form)
			out <- outcome{form: form, op: op, err: err}
		})
	}
	wg.Wait()
	close(out)
	var winner outcome
	var successes int
	for result := range out {
		if result.err == nil {
			successes++
			winner = result
		} else if !errors.Is(result.err, ErrNoCredit) {
			t.Fatalf("unexpected sale error: %v", result.err)
		}
	}
	if successes != 1 {
		t.Fatalf("accepted %d sales for one credit", successes)
	}
	again, _, err := sales.Create(&seller, winner.form)
	if err != nil || again.AccountId != winner.op.AccountId {
		t.Fatalf("replayed sale: %#v %v", again, err)
	}
	checkBalance(t, seller.Id, "ssh", 0)
	if _, err := sales.CompleteSale(winner.op.AccountId, false); err != nil {
		t.Fatal(err)
	}
	checkBalance(t, seller.Id, "ssh", 1)
}

func TestSalesAllocatedIndependentCapAndRefund(t *testing.T) {
	root, seller, ids := salesFixture(t, SalesAllocated, map[string]int64{SalesBytes: 1000 * oneGB})
	var sales SalesService
	quantity := map[model.Protocol]int64{model.SSH: 60 * oneGB, model.OPENVPN: 40 * oneGB}
	op := makeSale(t, seller, SalesForm{Email: "split-sale", Months: 2, Inbounds: ids[:2], Allocated: quantity})
	db := database.GetDB()
	checkBalance(t, seller.Id, SalesBytes, 900*oneGB)
	for i, value := range []int64{61 * oneGB, 17 * oneGB} {
		if err := db.Model(&model.AccountInbound{}).Where("account_id = ? AND inbound_id = ?", op.AccountId, ids[i]).
			Update("all_time", value).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&xray.ClientTraffic{}).Where("email = ?", "split-sale").Update("all_time", 78*oneGB).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := sales.SettleTraffic(); err != nil {
		t.Fatal(err)
	}
	var members []model.AccountInbound
	if err := db.Where("account_id = ?", op.AccountId).Order("inbound_id").Find(&members).Error; err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 || MembershipEnabled(&members[0]) || !MembershipEnabled(&members[1]) {
		t.Fatalf("wrong membership state after a single cap: %+v", members)
	}
	change := SalesServiceAction{Key: uuid.NewString(), AccountId: op.AccountId, Action: "delete"}
	if _, _, err := sales.AccountAction(&seller, change); !errors.Is(err, ErrSalesScope) {
		t.Fatalf("seller delete: %v", err)
	}
	if _, _, err := sales.AccountAction(&root, change); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.SoldService{}).Where("account_id = ?", op.AccountId).Update("delete_after", 1).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := sales.SettleTraffic(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sales.AccountAction(&root, change); err != nil {
		t.Fatal(err)
	}
	if _, err := sales.SettleTraffic(); err != nil {
		t.Fatal(err)
	}
	checkBalance(t, seller.Id, SalesBytes, 923*oneGB)
}

func TestSalesAggregateDebtAndIndependentFreeze(t *testing.T) {
	root, seller, ids := salesFixture(t, SalesMetered, map[string]int64{SalesBytes: 30})
	var sales SalesService
	first := makeSale(t, seller, SalesForm{Email: "metered-one", Months: 1, Inbounds: ids[:2]})
	second := makeSale(t, seller, SalesForm{Email: "metered-two", Months: 3, Inbounds: ids[1:]})
	db := database.GetDB()
	freeze := SalesServiceAction{Key: uuid.NewString(), AccountId: first.AccountId, Action: "freeze", PreserveTime: true}
	if _, _, err := sales.AccountAction(&root, freeze); err != nil {
		t.Fatal(err)
	}
	for email, total := range map[string]int64{"metered-one": 21, "metered-two": 19} {
		if err := db.Model(&xray.ClientTraffic{}).Where("email = ?", email).Update("all_time", total).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, err := sales.SettleTraffic(); err != nil {
			t.Fatal(err)
		}
	}
	checkBalance(t, seller.Id, SalesBytes, -10)
	var paused model.ServicePause
	if err := db.Take(&paused, "account_id = ?", first.AccountId).Error; err != nil || paused.Causes != pauseManual|pauseBalance || paused.RemainingMillis == 0 {
		t.Fatalf("wrong independent holds: %+v %v", paused, err)
	}
	if err := sales.AdjustCredit(&root, CreditChange{UserId: seller.Id, Unit: SalesBytes, Delta: 25, Reason: "test credit", Key: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	if _, err := sales.SettleTraffic(); err != nil {
		t.Fatal(err)
	}
	checkBalance(t, seller.Id, SalesBytes, 15)
	var state model.Account
	if err := db.Take(&state, second.AccountId).Error; err != nil || !state.Enable {
		t.Fatalf("credit hold was not released: %v", err)
	}
	var remaining model.ServicePause
	if err := db.Take(&remaining, "account_id = ?", first.AccountId).Error; err != nil || remaining.Causes != pauseManual || remaining.RemainingMillis != paused.RemainingMillis {
		t.Fatalf("manual hold was altered: %+v %v", remaining, err)
	}
	free := SalesServiceAction{Key: uuid.NewString(), AccountId: first.AccountId, Action: "unfreeze"}
	if _, _, err := sales.AccountAction(&root, free); err != nil {
		t.Fatal(err)
	}
	state = model.Account{}
	if err := db.Take(&state, first.AccountId).Error; err != nil || !state.Enable || state.ExpiryTime < time.Now().UnixMilli()+paused.RemainingMillis-1000 {
		t.Fatalf("frozen validity did not resume: %v %+v", err, state)
	}
}

func TestSalesFailedProjectionRollsBackReservation(t *testing.T) {
	_, seller, ids := salesFixture(t, SalesAllocated, map[string]int64{SalesBytes: 100})
	db := database.GetDB()
	// One malformed second membership must leave neither an account nor a charge.
	if err := db.Model(&model.Inbound{}).Where("id = ?", ids[1]).Update("settings", "broken json").Error; err != nil {
		t.Fatal(err)
	}
	form := SalesForm{Key: uuid.NewString(), Email: "broken-sale", Months: 1, Inbounds: ids[:2],
		Allocated: map[model.Protocol]int64{model.SSH: 20, model.OPENVPN: 30}}
	var sales SalesService
	if _, _, err := sales.Create(&seller, form); err == nil {
		t.Fatal("invalid membership succeeded")
	}
	checkBalance(t, seller.Id, SalesBytes, 100)
	var count int64
	if err := db.Model(&model.Account{}).Where("email = ?", form.Email).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("failed sale remained in database: %d %v", count, err)
	}
}

func TestSalesSharedInboundDomainAndOperatorFreeze(t *testing.T) {
	root, seller, ids := salesFixture(t, SalesAccounts, map[string]int64{"ssh": 3})
	var sales SalesService
	form := SalesProfileForm{Username: "other", Password: "only-a-test-fixture", Enable: true, Mode: SalesAccounts, Terms: 7,
		Initial: map[string]int64{"ssh": 2}, Grants: []SalesGrant{{InboundId: ids[0], Host: "another.example.org"}}}
	if _, err := sales.SaveProfile(&seller, form); !errors.Is(err, ErrSalesScope) {
		t.Fatalf("non-root set a domain: %v", err)
	}
	otherId, err := sales.SaveProfile(&root, form)
	if err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	var other model.User
	if err := db.Take(&other, otherId).Error; err != nil {
		t.Fatal(err)
	}
	makeSale(t, seller, SalesForm{Email: "first", Inbounds: ids[:1], Months: 1})
	makeSale(t, other, SalesForm{Email: "second", Inbounds: ids[:1], Months: 1})
	if h := SalesEndpoint(ids[0], "first", "fallback.example.org"); h != "edge.example.org" {
		t.Fatalf("first domain %q", h)
	}
	if h := SalesEndpoint(ids[0], "second", "fallback.example.org"); h != "another.example.org" {
		t.Fatalf("second domain %q", h)
	}
	for _, withServices := range []bool{false, true} {
		if _, err := sales.FreezeOperator(&root, OperatorFreezeForm{UserId: seller.Id, Freeze: true, Services: withServices}); err != nil {
			t.Fatal(err)
		}
		var inbound model.Inbound
		if err := db.Take(&inbound, ids[0]).Error; err != nil {
			t.Fatal(err)
		}
		var settings struct{ Clients []model.Client }
		if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
			t.Fatal(err)
		}
		if !inbound.Enable || len(settings.Clients) != 2 {
			t.Fatal("shared inbound was stopped or a customer removed")
		}
		for _, client := range settings.Clients {
			if client.Enable != (client.Email != "first" || !withServices) {
				t.Fatalf("unexpected state of %q for withServices=%v", client.Email, withServices)
			}
		}
	}
}

func FuzzValidSalesHost(f *testing.F) {
	for _, input := range []string{"example.org", "edge-1.example.org", "https://example.org", "127.0.0.1", "x.example.org:80", "x.\nnet"} {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, input string) {
		host, err := validSalesHost(input)
		if err == nil {
			if round, err := validSalesHost(host); err != nil || round != host {
				t.Fatalf("hostname normalization is not stable: %q, %q", host, round)
			}
		}
	})
}
