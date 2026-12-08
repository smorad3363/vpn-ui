package service

import (
	"encoding/json"
	"errors"
	"reflect"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"gorm.io/gorm"
)

func mustSettingsEntries(settings string) []map[string]any {
	var wrapper struct {
		Clients []map[string]any `json:"clients"`
	}
	_ = json.Unmarshal([]byte(settings), &wrapper)
	return wrapper.Clients
}

func protectManagedInboundUpdate(tx *gorm.DB, inbound *model.Inbound) error {
	managed, err := ManagedInbound(tx, inbound.Id)
	if err != nil || !managed {
		return err
	}
	var saved model.Inbound
	if err := tx.Take(&saved, inbound.Id).Error; err != nil {
		return err
	}
	if inbound.Protocol != saved.Protocol || !reflect.DeepEqual(mustSettingsEntries(inbound.Settings), mustSettingsEntries(saved.Settings)) {
		return ErrManagedService
	}
	return (SalesService{}).CheckMembershipDeviceLimit(tx, *inbound)
}

func (s *InboundService) FilterManagedInbound(inbound *model.Inbound, userId int) error {
	var blocked []string
	err := database.GetDB().Table("accounts").
		Joins("JOIN sold_services ON sold_services.account_id = accounts.id").
		Joins("JOIN account_inbounds ON account_inbounds.account_id = accounts.id").
		Where("account_inbounds.inbound_id = ? AND sold_services.user_id <> ?", inbound.Id, userId).
		Pluck("accounts.email", &blocked).Error
	if err != nil || len(blocked) == 0 {
		return err
	}
	hidden := map[string]bool{}
	for _, email := range blocked {
		hidden[accountKey(email)] = true
	}
	allowed := map[string]bool{}
	for _, client := range mustSettingsEntries(inbound.Settings) {
		email, _ := client["email"].(string)
		if !hidden[accountKey(email)] {
			allowed[accountKey(email)] = true
		}
	}
	s.FilterInboundForReseller(inbound, allowed)
	return nil
}

// SalesEndpoint overrides only the public host, after the renderer has selected
// its effective port and transport. Ownership is determined by the stored account.
func SalesEndpoint(inboundId int, email, host string) string {
	db := database.GetDB()
	if db == nil || email == "" || inboundId == 0 {
		return host
	}
	var domain model.SalesDomain
	err := db.Table("sales_domains").
		Joins("JOIN account_inbounds ON account_inbounds.inbound_id = sales_domains.inbound_id").
		Joins("JOIN accounts ON accounts.id = account_inbounds.account_id").
		Where("sales_domains.inbound_id = ? AND LOWER(TRIM(accounts.email)) = ?", inboundId, accountKey(email)).
		Where(`(EXISTS (SELECT 1 FROM service_ownerships WHERE account_id = accounts.id AND user_id = sales_domains.user_id)
			OR EXISTS (SELECT 1 FROM reseller_clients WHERE LOWER(TRIM(reseller_clients.email)) = LOWER(TRIM(accounts.email))
				AND reseller_clients.user_id = sales_domains.user_id))`).
		Take(&domain).Error
	if err == nil && domain.Host != "" {
		return domain.Host
	}
	return host
}

func ManagedAccountEmail(email string) bool {
	db := database.GetDB()
	return db != nil && errors.Is(ProtectManagedEmail(db, email), ErrManagedService)
}
