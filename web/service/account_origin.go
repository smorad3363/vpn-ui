package service

import (
	"encoding/json"
	"strings"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"gorm.io/gorm/clause"
)

// Only exact, explicitly configured host routes are evidence. The legacy blank
// route did not distinguish a reseller from the primary bot.
func RecordAccountSalesOrigin(actor int, posted *model.Inbound, host string, started int64) {
	db := database.GetDB()
	domain := normalizeDeliveryDomain(host)
	if db == nil || actor <= 0 || posted == nil || domain == "" {
		return
	}
	var route model.DeliveryBinding
	if err := db.Where("actor_id = ? AND inbound_id = ? AND domain = ?", actor, posted.Id, domain).First(&route).Error; err != nil {
		return
	}
	var bot model.DeliveryBot
	if err := db.First(&bot, "id = ?", route.BotID).Error; err != nil {
		return
	}
	var req struct {
		Clients []struct {
			Email   string `json:"email"`
			SubID   string `json:"subId"`
			Comment string `json:"comment"`
		} `json:"clients"`
	}
	if json.Unmarshal([]byte(posted.Settings), &req) != nil {
		return
	}
	for _, item := range req.Clients {
		if _, ok := deliveryRecipient(item.Comment); !ok || strings.TrimSpace(item.Email) == "" || item.SubID == "" {
			continue
		}
		var a model.Account
		if err := db.Where("email = ? AND sub_id = ? AND comment = ? AND created_at >= ?", item.Email, item.SubID, item.Comment, started).First(&a).Error; err != nil {
			continue
		}
		// AddClient can add memberships to an old account. Do not reattribute it.
		origin := model.AccountSalesOrigin{AccountID: a.Id, AccountCreatedAt: a.CreatedAt, BotID: bot.ID, BotUsername: bot.Username, RequestHost: domain}
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&origin).Error; err != nil {
			logger.Warning("recording account sales origin failed")
		}
	}
}
