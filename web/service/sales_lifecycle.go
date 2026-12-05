package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func salesTraffic(tx *gorm.DB, account *model.Account) (xray.ClientTraffic, error) {
	var traffic xray.ClientTraffic
	err := tx.Where("email = ?", account.Email).Take(&traffic).Error
	return traffic, err
}

func updateSalesPause(tx *gorm.DB, account *model.Account, cause uint8, freeze, pauseTime bool, now int64) ([]int, error) {
	pause := model.ServicePause{AccountId: account.Id}
	err := tx.Take(&pause, "account_id = ?", account.Id).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	before := pause
	expiry := account.ExpiryTime
	enabled := account.Enable
	if freeze {
		if pause.Causes == 0 {
			pause.WasEnabled = enabled
		}
		pause.Causes |= cause
		if pauseTime && (expiry > now || pause.PauseClock != 0) {
			pause.PauseClock |= cause
		} else {
			pause.PauseClock &^= cause
		}
		enabled = false
	} else {
		pause.Causes &^= cause
		pause.PauseClock &^= cause
	}
	if before == pause {
		return nil, nil
	}
	if before.PauseClock == 0 && pause.PauseClock != 0 {
		pause.RemainingMillis = expiry - now
		expiry = 0
	} else if before.PauseClock != 0 && pause.PauseClock == 0 {
		expiry = now + pause.RemainingMillis
		pause.RemainingMillis = 0
	}
	if pause.Causes == 0 {
		enabled = pause.WasEnabled && (expiry == 0 || expiry > now)
		if err := tx.Delete(&pause).Error; err != nil {
			return nil, err
		}
	} else if err := tx.Save(&pause).Error; err != nil {
		return nil, err
	}
	return setSalesAccount(tx, account, enabled, expiry)
}

func saleShares(tx *gorm.DB, account int, total int64) ([]model.ServiceShare, []int, error) {
	var shares []model.ServiceShare
	if err := tx.Where("account_id = ?", account).Find(&shares).Error; err != nil {
		return nil, nil, err
	}
	if len(shares) == 0 {
		return nil, nil, errors.New("no recorded volume allocation")
	}
	type measuredMembership struct {
		model.AccountInbound
		Protocol model.Protocol
	}
	var members []measuredMembership
	if err := tx.Table("account_inbounds").Select("account_inbounds.*, inbounds.protocol").
		Joins("JOIN inbounds ON inbounds.id = account_inbounds.inbound_id").
		Where("account_inbounds.account_id = ?", account).Scan(&members).Error; err != nil {
		return nil, nil, err
	}
	usage := map[model.Protocol]int64{}
	var mapped int64
	var residual model.Protocol
	for _, member := range members {
		usage[member.Protocol] += member.AllTime
		mapped += member.AllTime
		if !isVpnProtocol(member.Protocol) {
			residual = member.Protocol
		}
	}
	if len(shares) == 1 {
		usage[shares[0].Protocol] = total
	} else if total > mapped && residual != "" {
		usage[residual] += total - mapped
	}
	depleted := map[model.Protocol]bool{}
	for i := range shares {
		share := &shares[i]
		n := max(share.Used, usage[share.Protocol])
		if n != share.Used {
			share.Used = n
			if err := tx.Save(share).Error; err != nil {
				return nil, nil, err
			}
		}
		depleted[share.Protocol] = share.Used >= share.Paid
	}
	var touched []int
	for _, membership := range members {
		enabled := !depleted[membership.Protocol]
		if MembershipEnabled(&membership.AccountInbound) == enabled {
			continue
		}
		if err := tx.Model(&model.AccountInbound{}).Where("account_id = ? AND inbound_id = ?", account, membership.InboundId).
			Update("enable", enabled).Error; err != nil {
			return nil, nil, err
		}
		touched = append(touched, membership.InboundId)
	}
	if len(touched) == 0 {
		return shares, nil, nil
	}
	var accounts AccountService
	projected, err := accounts.ProjectAccount(tx, account)
	return shares, appendSalesTouched(touched, projected...), err
}

func settleSalesTraffic(tx *gorm.DB, item *model.SoldService, account *model.Account, traffic xray.ClientTraffic) ([]int, error) {
	switch item.Mode {
	case SalesMetered:
		if traffic.AllTime <= item.LastBytes {
			return nil, nil
		}
		if err := changeSalesWallet(tx, 0, item.UserId, account.Id, SalesBytes,
			item.LastBytes-traffic.AllTime, "usage", "", true); err != nil {
			return nil, err
		}
		item.LastBytes = traffic.AllTime
		return nil, tx.Save(item).Error
	case SalesAllocated:
		_, touched, err := saleShares(tx, account.Id, traffic.AllTime)
		return touched, err
	}
	return nil, nil
}

func updateMeteredHolds(tx *gorm.DB, user int, now int64) ([]int, error) {
	var rows []model.SoldService
	q := tx.Where("mode = ? AND provisioning = ? AND delete_pending = ?", SalesMetered, false, false)
	if user != 0 {
		q = q.Where("user_id = ?", user)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	var touched []int
	balances := map[int]bool{}
	for _, item := range rows {
		empty, ok := balances[item.UserId]
		if !ok {
			wallet, err := loadSalesWallet(tx, item.UserId, SalesBytes)
			if err != nil {
				return nil, err
			}
			empty = wallet.Balance <= 0
			balances[item.UserId] = empty
		}
		var account model.Account
		if err := tx.Take(&account, item.AccountId).Error; err != nil {
			return nil, err
		}
		changes, err := updateSalesPause(tx, &account, pauseBalance, empty, false, now)
		if err != nil {
			return nil, err
		}
		touched = appendSalesTouched(touched, changes...)
	}
	return touched, nil
}

func (SalesService) SettleTraffic() ([]int, error) {
	var touched []int
	now := time.Now().UnixMilli()
	err := salesWrite(func(tx *gorm.DB) error {
		var rows []model.SoldService
		if err := tx.Where("provisioning = ? AND (mode IN ? OR delete_pending = ?)", false, []string{SalesMetered, SalesAllocated}, true).
			Find(&rows).Error; err != nil {
			return err
		}
		for _, item := range rows {
			var account model.Account
			if err := tx.Take(&account, item.AccountId).Error; err != nil {
				return err
			}
			traffic, err := salesTraffic(tx, &account)
			if err != nil {
				return err
			}
			changes, err := settleSalesTraffic(tx, &item, &account, traffic)
			if err != nil {
				return err
			}
			touched = appendSalesTouched(touched, changes...)
			if item.DeletePending && now >= item.DeleteAfter {
				changes, err := settleSaleDeletion(tx, &item, &account, false)
				if err != nil {
					return err
				}
				touched = appendSalesTouched(touched, changes...)
			}
		}
		changes, err := updateMeteredHolds(tx, 0, now)
		touched = appendSalesTouched(touched, changes...)
		return err
	})
	return touched, err
}

type SalesServiceAction struct {
	Key          string                   `json:"key"`
	AccountId    int                      `json:"accountId"`
	Action       string                   `json:"action"`
	Months       int                      `json:"months"`
	Allocated    map[model.Protocol]int64 `json:"allocated"`
	PreserveTime bool                     `json:"preserveTime"`
	Reason       string                   `json:"reason"`
}

func (SalesService) AccountAction(actor *model.User, form SalesServiceAction) (*model.SalesOperation, []int, error) {
	var operation *model.SalesOperation
	var changes []int
	now := time.Now().UnixMilli()
	err := salesWrite(func(tx *gorm.DB) error {
		if err := checkSalesActor(tx, actor, false); err != nil {
			return err
		}
		if len(form.Reason) > 240 {
			return errors.New("reason is too long")
		}
		var fresh bool
		var err error
		operation, fresh, err = salesRequest(tx, actor.Id, form.Key, form.Action, form)
		if err != nil || !fresh {
			return err
		}
		var account model.Account
		if err := tx.Take(&account, form.AccountId).Error; err != nil {
			return ErrSalesScope
		}
		var item model.SoldService
		if err := tx.Take(&item, "account_id = ?", account.Id).Error; err != nil {
			return ErrSalesScope
		}
		if !actor.IsSuperAdmin && item.UserId != actor.Id {
			return ErrSalesScope
		}
		if item.DeletePending || item.Provisioning {
			return errors.New("service is processing another operation")
		}
		operation.AccountId = account.Id
		operation.Status = "complete"
		switch form.Action {
		case "delete":
			if !actor.IsSuperAdmin && item.Mode != SalesMetered {
				return ErrSalesScope
			}
			changes, err = updateSalesPause(tx, &account, pauseDelete, true, false, now)
			if err != nil {
				return err
			}
			// The collection tick finishes recording bytes before it settles this
			// deletion. Keep ownership and the counter available until that point.
			item.DeletePending, item.DeleteAfter = true, now+int64(20*time.Second/time.Millisecond)
			item.DeleteActor, item.DeleteKey = actor.Id, operation.Key
			operation.Status = "settling"
			if err := tx.Save(&item).Error; err != nil {
				return err
			}
		case "freeze", "unfreeze":
			if !actor.IsSuperAdmin {
				return ErrSalesScope
			}
			changes, err = updateSalesPause(tx, &account, pauseManual, form.Action == "freeze", form.PreserveTime, now)
			if err != nil {
				return err
			}
		case "renew", "add-volume":
			if !actor.IsReseller || item.UserId != actor.Id {
				return ErrSalesScope
			}
			changes, err = renewSale(tx, actor, form, &item, &account, now)
			if err != nil {
				return err
			}
		default:
			return errors.New("unknown service action")
		}
		if err := saleEvent(tx, actor.Id, item.UserId, account.Id, form.Action, item.Mode, 0, int64(form.Months), form.Reason); err != nil {
			return err
		}
		return tx.Save(operation).Error
	})
	return operation, changes, err
}

func renewSale(tx *gorm.DB, actor *model.User, form SalesServiceAction, item *model.SoldService, account *model.Account, now int64) ([]int, error) {
	ids, err := salesMembershipIds(tx, account.Id)
	if err != nil {
		return nil, err
	}
	months := form.Months
	if form.Action == "add-volume" {
		if item.Mode != SalesAllocated || months != 0 {
			return nil, errors.New("volume additions are available for allocated services")
		}
		// Check membership grants without imposing a term on a traffic-only sale.
		var granted int64
		if err := tx.Model(&model.InboundAccess{}).Where("user_id = ? AND inbound_id IN ?", actor.Id, ids).Count(&granted).Error; err != nil {
			return nil, err
		}
		if len(ids) == 0 || int(granted) != len(ids) {
			return nil, ErrSalesScope
		}
		return addSaleVolume(tx, actor, form, item, account)
	}
	allocations := form.Allocated
	if item.Mode == SalesAllocated && len(allocations) == 0 {
		return nil, errors.New("choose the additional volume for this renewal")
	}
	quote, err := salesQuote(tx, actor, SalesForm{Months: months, Inbounds: ids, Allocated: allocations}, item.Mode)
	if err != nil {
		return nil, err
	}
	// A term extension does not purchase bytes. An optional volume amount in
	// the same renewal is independently priced and posted.
	changes := []int(nil)
	switch {
	case item.Mode == SalesAllocated && len(form.Allocated) > 0:
		changes, err = addSaleVolume(tx, actor, form, item, account)
	case item.Mode == SalesAccounts:
		if quote.DeviceLimit != item.DeviceLimit {
			return nil, errors.New("the device limit has changed for this plan")
		}
		err = changeSalesWallet(tx, actor.Id, item.UserId, account.Id, quote.Unit, -quote.Charge, "renewal-credit", form.Reason, false)
	}
	if err != nil {
		return nil, err
	}
	var pause model.ServicePause
	err = tx.Take(&pause, "account_id = ?", account.Id).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	duration := int64(months) * salesMonth
	if pause.Causes != 0 {
		pause.WasEnabled = true
		if pause.PauseClock != 0 {
			pause.RemainingMillis += duration
			return changes, tx.Save(&pause).Error
		}
		if err := tx.Save(&pause).Error; err != nil {
			return nil, err
		}
	}
	projected, err := setSalesAccount(tx, account, pause.Causes == 0, max(now, account.ExpiryTime)+duration)
	return appendSalesTouched(changes, projected...), err
}

func addSaleVolume(tx *gorm.DB, actor *model.User, form SalesServiceAction, item *model.SoldService, account *model.Account) ([]int, error) {
	if len(form.Allocated) == 0 {
		return nil, errors.New("set the additional volume")
	}
	for protocol, n := range form.Allocated {
		var share model.ServiceShare
		if n <= 0 {
			return nil, errors.New("additional volume must be positive")
		}
		if err := tx.Where("account_id = ? AND protocol = ?", account.Id, protocol).Take(&share).Error; err != nil {
			return nil, errors.New("protocol is not part of this sale")
		}
		if share.Paid > int64(^uint64(0)>>1)-n {
			return nil, errors.New("volume is outside supported range")
		}
		if err := changeSalesWallet(tx, actor.Id, item.UserId, account.Id, SalesBytes, -n, "additional-volume", string(protocol), false); err != nil {
			return nil, err
		}
		if err := tx.Model(&share).Update("paid", share.Paid+n).Error; err != nil {
			return nil, err
		}
	}
	traffic, err := salesTraffic(tx, account)
	if err != nil {
		return nil, err
	}
	return settleSalesTraffic(tx, item, account, traffic)
}

func settleSaleDeletion(tx *gorm.DB, item *model.SoldService, account *model.Account, failedProvision bool) ([]int, error) {
	if item.Mode == SalesAllocated {
		var shares []model.ServiceShare
		if err := tx.Where("account_id = ?", account.Id).Find(&shares).Error; err != nil {
			return nil, err
		}
		for _, share := range shares {
			n := max(share.Paid-share.Used, 0)
			if n > 0 {
				if err := changeSalesWallet(tx, item.DeleteActor, item.UserId, account.Id, SalesBytes, n, "refund", string(share.Protocol), false); err != nil {
					return nil, err
				}
			}
		}
	}
	if failedProvision && item.Mode == SalesAccounts {
		var charge model.PanelEvent
		if err := tx.Where("account_id = ? AND action = ?", account.Id, "reserve").Take(&charge).Error; err != nil {
			return nil, err
		}
		if err := changeSalesWallet(tx, 0, item.UserId, account.Id, charge.Unit, charge.Before-charge.After, "release", "provisioning failed", false); err != nil {
			return nil, err
		}
	}
	ids, err := salesMembershipIds(tx, account.Id)
	if err != nil {
		return nil, err
	}
	var accounts AccountService
	if err := accounts.SetMemberships(tx, account.Id, nil); err != nil {
		return nil, err
	}
	changes, err := accounts.ProjectAccount(tx, account.Id)
	if err != nil {
		return nil, err
	}
	for _, row := range []any{&model.ServiceOwnership{}, &model.ServiceShare{}, &model.ServicePause{}, item} {
		if err := tx.Where("account_id = ?", account.Id).Delete(row).Error; err != nil {
			return nil, err
		}
	}
	for _, row := range []any{&model.ResellerClient{}, &xray.ClientTraffic{}} {
		if err := tx.Where("email = ?", account.Email).Delete(row).Error; err != nil {
			return nil, err
		}
	}
	if err := tx.Delete(account).Error; err != nil {
		return nil, err
	}
	key, actor, status := item.DeleteKey, item.DeleteActor, "complete"
	if failedProvision {
		key, actor, status = item.ProvisionKey, item.UserId, "failed"
	}
	if err := tx.Model(&model.SalesOperation{}).Where("actor_id = ? AND key = ?", actor, key).Update("status", status).Error; err != nil {
		return nil, err
	}
	if err := saleEvent(tx, actor, item.UserId, account.Id, "settled-"+status, item.Mode, 0, 0, ""); err != nil {
		return nil, err
	}
	return appendSalesTouched(ids, changes...), nil
}

type SalesProvision struct {
	AccountId int
	Inbounds  []int
}

func (SalesService) PendingSales() ([]SalesProvision, error) {
	tx := database.GetDB()
	var pending []model.SoldService
	if err := tx.Where("provisioning = ?", true).Find(&pending).Error; err != nil {
		return nil, err
	}
	var sales []SalesProvision
	for _, item := range pending {
		ids, err := salesMembershipIds(tx, item.AccountId)
		if err != nil {
			return nil, err
		}
		sales = append(sales, SalesProvision{AccountId: item.AccountId, Inbounds: ids})
	}
	return sales, nil
}

func (SalesService) ActivateSale(id int) error {
	now := time.Now().UnixMilli()
	return salesWrite(func(tx *gorm.DB) error {
		var item model.SoldService
		if err := tx.Where("account_id = ? AND provisioning = ?", id, true).Take(&item).Error; err != nil {
			return err
		}
		var account model.Account
		if err := tx.Take(&account, id).Error; err != nil {
			return err
		}
		var op model.SalesOperation
		if err := tx.Where("actor_id = ? AND key = ?", item.UserId, item.ProvisionKey).Take(&op).Error; err != nil {
			return err
		}
		if op.Status == "applying" {
			return nil
		}
		expiry := now + max(account.ExpiryTime-op.At, salesMonth)
		var freeze model.OperatorFreeze
		err := tx.Where("user_id = ? AND services = ?", item.UserId, true).Take(&freeze).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		_, err = setSalesAccount(tx, &account, true, expiry)
		if err != nil {
			return err
		}
		if freeze.Services {
			_, err = updateSalesPause(tx, &account, pauseOperator, true, freeze.PauseClock, now)
			if err != nil {
				return err
			}
		}
		if item.Mode == SalesMetered {
			wallet, err := loadSalesWallet(tx, item.UserId, SalesBytes)
			if err != nil {
				return err
			}
			if wallet.Balance <= 0 {
				if _, err := updateSalesPause(tx, &account, pauseBalance, true, false, now); err != nil {
					return err
				}
			}
		}
		return tx.Model(&op).Update("status", "applying").Error
	})
}

func (SalesService) CompleteSale(id int, ready bool) ([]int, error) {
	var changes []int
	err := salesWrite(func(tx *gorm.DB) error {
		var item model.SoldService
		if err := tx.Where("account_id = ? AND provisioning = ?", id, true).Take(&item).Error; err != nil {
			return err
		}
		var account model.Account
		if err := tx.Take(&account, id).Error; err != nil {
			return err
		}
		if !ready {
			var err error
			changes, err = settleSaleDeletion(tx, &item, &account, true)
			return err
		}
		if err := tx.Model(&item).Update("provisioning", false).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.SalesOperation{}).Where("actor_id = ? AND key = ?", item.UserId, item.ProvisionKey).
			Update("status", "complete").Error; err != nil {
			return err
		}
		if item.Mode == SalesMetered {
			var err error
			changes, err = updateMeteredHolds(tx, item.UserId, time.Now().UnixMilli())
			if err != nil {
				return err
			}
		}
		return saleEvent(tx, item.UserId, item.UserId, item.AccountId, "sale-ready", item.Mode, 0, 0, "")
	})
	return changes, err
}

func (SalesService) Operation(actor *model.User, key string) (model.SalesOperation, error) {
	var op model.SalesOperation
	err := database.GetDB().Where("actor_id = ? AND key = ?", actor.Id, key).Take(&op).Error
	return op, err
}

type OperatorFreezeForm struct {
	UserId       int    `json:"userId"`
	Freeze       bool   `json:"freeze"`
	Services     bool   `json:"services"`
	PreserveTime bool   `json:"preserveTime"`
	Reason       string `json:"reason"`
}

func operatorAccountIds(tx *gorm.DB, userId int) ([]int, error) {
	var ids []int
	err := tx.Raw(`SELECT account_id FROM service_ownerships WHERE user_id = ?
		UNION SELECT accounts.id FROM accounts JOIN reseller_clients
		ON LOWER(TRIM(accounts.email)) = LOWER(TRIM(reseller_clients.email))
		WHERE reseller_clients.user_id = ? AND NOT EXISTS
		(SELECT 1 FROM service_ownerships WHERE account_id = accounts.id)`, userId, userId).Scan(&ids).Error
	return ids, err
}

func (SalesService) FreezeCount(actor *model.User, user int) (int, error) {
	if actor == nil || !actor.IsSuperAdmin {
		return 0, ErrSalesScope
	}
	ids, err := operatorAccountIds(database.GetDB(), user)
	return len(ids), err
}

func (SalesService) FreezeOperator(actor *model.User, form OperatorFreezeForm) ([]int, error) {
	var changes []int
	err := salesWrite(func(tx *gorm.DB) error {
		if err := checkSalesActor(tx, actor, true); err != nil || form.UserId == actor.Id {
			return ErrSalesScope
		}
		if len(form.Reason) > 240 {
			return errors.New("reason is too long")
		}
		var user model.User
		if err := tx.Where("id = ? AND is_super_admin = ?", form.UserId, false).Take(&user).Error; err != nil {
			return ErrSalesScope
		}
		freeze := model.OperatorFreeze{UserId: user.Id, WasEnabled: user.Enable}
		err := tx.Take(&freeze, "user_id = ?", user.Id).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if !form.Freeze && errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		ids, err := operatorAccountIds(tx, user.Id)
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		for _, id := range ids {
			var account model.Account
			if err := tx.Take(&account, id).Error; err != nil {
				return err
			}
			touched, err := updateSalesPause(tx, &account, pauseOperator, form.Freeze && form.Services, form.PreserveTime, now)
			if err != nil {
				return err
			}
			changes = appendSalesTouched(changes, touched...)
		}
		enabled := !form.Freeze && freeze.WasEnabled
		if err := tx.Model(&user).Update("enable", enabled).Error; err != nil {
			return err
		}
		if form.Freeze {
			freeze.Services, freeze.PauseClock = form.Services, form.PreserveTime && form.Services
			err = tx.Save(&freeze).Error
		} else {
			err = tx.Delete(&freeze).Error
		}
		if err != nil {
			return err
		}
		action := "operator-unfreeze"
		if form.Freeze {
			action = "operator-freeze"
		}
		return saleEvent(tx, actor.Id, user.Id, 0, action, "", 0, int64(len(ids)), form.Reason)
	})
	return changes, err
}

func (SalesService) AssignOwner(actor *model.User, accountId, userId int, reason string) error {
	return salesWrite(func(tx *gorm.DB) error {
		if err := checkSalesActor(tx, actor, true); err != nil {
			return err
		}
		if strings.TrimSpace(reason) == "" || len(reason) > 240 {
			return errors.New("reason is required")
		}
		var account model.Account
		if err := tx.Take(&account, accountId).Error; err != nil {
			return ErrSalesScope
		}
		if err := ProtectManagedEmail(tx, account.Email); err != nil {
			return err
		}
		var resellerCount int64
		if err := tx.Model(&model.ResellerClient{}).Where("LOWER(TRIM(email)) = ?", accountKey(account.Email)).Count(&resellerCount).Error; err != nil {
			return err
		}
		if resellerCount != 0 {
			return errors.New("service already has a reseller")
		}
		var user model.User
		if err := tx.Where("id = ? AND is_reseller = ?", userId, false).Take(&user).Error; err != nil {
			return ErrSalesScope
		}
		var frozen int64
		if err := tx.Model(&model.ServicePause{}).Where("account_id = ?", accountId).Count(&frozen).Error; err != nil {
			return err
		}
		if frozen != 0 {
			return errors.New("release the service holds before reassigning ownership")
		}
		owner := model.ServiceOwnership{AccountId: accountId, UserId: userId}
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&owner).Error; err != nil {
			return err
		}
		return saleEvent(tx, actor.Id, userId, accountId, "assign-owner", "", 0, int64(userId), reason)
	})
}

func RecordOperatorAccount(user *model.User, email string) error {
	if user == nil || user.IsReseller {
		return nil
	}
	tx := database.GetDB()
	var account model.Account
	if err := tx.Where("LOWER(TRIM(email)) = ?", accountKey(email)).Take(&account).Error; err != nil {
		return err
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.ServiceOwnership{AccountId: account.Id, UserId: user.Id}).Error
}

func SetOperationalAlert(key string, level int, detail string) error {
	return setPanelAlert(database.GetDB(), model.PanelAlert{Key: key, Kind: "operations", Severity: level, Detail: detail})
}

func (SalesService) CheckMembershipDeviceLimit(tx *gorm.DB, inbound model.Inbound) error {
	var ids []int
	if err := tx.Table("account_inbounds").
		Joins("JOIN sold_services ON sold_services.account_id = account_inbounds.account_id").
		Where("account_inbounds.inbound_id = ? AND sold_services.mode = ?", inbound.Id, SalesAccounts).
		Pluck("sold_services.device_limit", &ids).Error; err != nil {
		return err
	}
	for _, limit := range ids {
		if limit != describeSalesProduct(inbound, "").DeviceLimit {
			return fmt.Errorf("inbound has sold accounts with a fixed limit of %d", limit)
		}
	}
	return nil
}
