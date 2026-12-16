package service

import (
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"gorm.io/gorm"
)

// The super-admin alert list gets only display fields, not bot tokens,
// credential fingerprints, or a full job dump. Existing alert keys already
// contain the full delivery job ID, so historical alerts need no migration.
type DeliveryAlertDetail struct {
	JobID       string `json:"jobId"`
	Email       string `json:"email"`
	AccountID   int    `json:"accountId,omitempty"`
	Recipient   string `json:"recipient"`
	BotID       string `json:"botId"`
	BotUsername string `json:"botUsername"`
	InboundID   int    `json:"inboundId"`
	RequestHost string `json:"requestHost"`
	Transport   string `json:"transport"`
	State       string `json:"state"`
	Reason      string `json:"reason"`
	Attempts    int    `json:"attempts"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
	Retryable   bool   `json:"retryable"`
}

func DeliveryAlertDetails(db *gorm.DB, alerts []model.PanelAlert) (map[string]DeliveryAlertDetail, error) {
	out := make(map[string]DeliveryAlertDetail)
	keys := map[string]string{}
	ids := []string{}
	for _, a := range alerts {
		if a.Kind != "openvpn-delivery" || !strings.HasPrefix(a.Key, "openvpn-delivery/") {
			continue
		}
		id := strings.TrimPrefix(a.Key, "openvpn-delivery/")
		if len(id) != 64 {
			continue
		}
		if _, err := hex.DecodeString(id); err != nil {
			continue
		}
		ids = append(ids, id)
		keys[id] = a.Key
	}
	if len(ids) == 0 {
		return out, nil
	}
	var jobs []model.DeliveryJob
	if err := db.Where("id IN ? AND state <> ?", ids, "archived").Find(&jobs).Error; err != nil {
		return nil, err
	}
	if len(jobs) == 0 {
		return out, nil
	}
	botIDs := []int64{}
	inboundIDs := []int{}
	emails := []string{}
	for _, j := range jobs {
		botIDs = append(botIDs, j.BotID)
		inboundIDs = append(inboundIDs, j.InboundID)
		emails = append(emails, j.Email)
	}
	var bots []model.DeliveryBot
	if err := db.Select("id", "username").Where("id IN ?", botIDs).Find(&bots).Error; err != nil {
		return nil, err
	}
	botNames := map[int64]string{}
	for _, b := range bots {
		botNames[b.ID] = b.Username
	}
	var bindings []model.DeliveryBinding
	if err := db.Where("inbound_id IN ?", inboundIDs).Find(&bindings).Error; err != nil {
		return nil, err
	}
	var inbounds []model.Inbound
	if err := db.Select("id", "protocol", "settings", "enable").Where("id IN ?", inboundIDs).Find(&inbounds).Error; err != nil {
		return nil, err
	}
	clients := map[int][]model.Client{}
	enabled := map[int]bool{}
	for _, in := range inbounds {
		if in.Protocol == model.OPENVPN {
			clients[in.Id], _ = (&InboundService{}).GetClients(&in)
			enabled[in.Id] = in.Enable
		}
	}
	var accounts []model.Account
	if err := db.Select("id", "email").Where("email IN ?", emails).Find(&accounts).Error; err != nil {
		return nil, err
	}
	accountIDs := map[string]int{}
	for _, a := range accounts {
		accountIDs[a.Email] = a.Id
	}
	now := time.Now().UnixMilli()
	for _, j := range jobs {
		d := DeliveryAlertDetail{JobID: j.ID, Email: j.Email, Recipient: strconv.FormatInt(j.Recipient, 10), BotID: strconv.FormatInt(j.BotID, 10), BotUsername: botNames[j.BotID], InboundID: j.InboundID, RequestHost: j.RequestHost, Transport: j.Transport, State: j.State, Reason: j.Reason, Attempts: j.Attempts, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt}
		matches := 0
		eligible := false
		for _, c := range clients[j.InboundID] {
			if c.Email != j.Email || deliveryIdentity(c) != j.Identity {
				continue
			}
			matches++
			recipient, ok := deliveryRecipient(c.Comment)
			eligible = c.Enable && ok && recipient == j.Recipient && (c.TgID == 0 || c.TgID == recipient) && (c.ExpiryTime <= 0 || c.ExpiryTime > now)
		}
		if matches == 1 {
			d.AccountID = accountIDs[j.Email]
		}
		if matches == 1 && eligible && enabled[j.InboundID] && d.BotUsername != "" && j.State == "failed" && j.MessageID == 0 && j.SecondMessageID == 0 {
			for _, b := range bindings {
				if !b.Disabled && b.ActorID == j.ActorID && b.InboundID == j.InboundID && b.BotID == j.BotID && b.Revision == j.BindingRevision && (b.Domain == "" || b.Domain == normalizeDeliveryDomain(j.RequestHost)) {
					d.Retryable = true
					break
				}
			}
		}
		out[keys[j.ID]] = d
	}
	return out, nil
}
