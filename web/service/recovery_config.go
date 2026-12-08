package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/mhsanaei/3x-ui/v2/database"
)

const zipTelegramSettingsKey = "telegramZIPBackupDelivery"

type TelegramBackupNotifications struct {
	Report          bool `json:"report" form:"report"`
	TechnicalLogs   bool `json:"technicalLogs" form:"technicalLogs"`
	RequestLogs     bool `json:"requestLogs" form:"requestLogs"`
	ExpiryReminders bool `json:"expiryReminders" form:"expiryReminders"`
}

type TelegramBackupSetup struct {
	TelegramBackupNotifications
	Enabled   bool   `json:"tgBotEnable" form:"tgBotEnable"`
	Token     string `json:"tgBotToken" form:"tgBotToken"`
	ChatIDs   string `json:"tgBotChatId" form:"tgBotChatId"`
	Proxy     string `json:"tgBotProxy" form:"tgBotProxy"`
	APIServer string `json:"tgBotAPIServer" form:"tgBotAPIServer"`
}

type zipTelegramSettings struct {
	TelegramBackupNotifications
	Destination string `json:"destination"`
}

func loadZIPTelegramSettings() (zipTelegramSettings, error) {
	value := zipTelegramSettings{
		TelegramBackupNotifications: TelegramBackupNotifications{Report: true, ExpiryReminders: true},
	}
	stored, err := (&SettingService{}).getSetting(zipTelegramSettingsKey)
	if database.IsNotFound(err) {
		return value, nil
	}
	if err != nil {
		return value, err
	}
	err = json.Unmarshal([]byte(stored.Value), &value)
	return value, err
}

func (c recoveryTelegramConfig) destination() string {
	data, _ := json.Marshal([]any{c.enabled, c.token, c.privateChatIDs(), c.proxy, c.apiServer})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func TelegramBackupStatus() (TelegramBackupNotifications, bool, error) {
	settings, err := loadZIPTelegramSettings()
	if err != nil {
		return TelegramBackupNotifications{}, false, err
	}
	config, err := loadRecoveryTelegramConfig(database.GetDB())
	return settings.TelegramBackupNotifications, config.destination() == settings.Destination, err
}

// SaveTelegramBackupSetup approves the Telegram settings a super admin just
// saved. Classic settings clients can still write their original fields, while
// a change there cannot redirect a ZIP containing server keys.
func SaveTelegramBackupSetup(input TelegramBackupSetup) error {
	config, err := loadRecoveryTelegramConfig(database.GetDB())
	if err != nil {
		return err
	}
	requested := recoveryTelegramConfig{
		enabled: input.Enabled, token: strings.TrimSpace(input.Token), chatIDs: strings.TrimSpace(input.ChatIDs),
		proxy: strings.TrimSpace(input.Proxy), apiServer: strings.TrimSpace(input.APIServer),
	}
	destination := requested.destination()
	if destination != config.destination() {
		return errors.New("Telegram settings changed. Save them before enabling ZIP delivery.")
	}
	previous, err := loadZIPTelegramSettings()
	if err != nil {
		return err
	}
	next := zipTelegramSettings{TelegramBackupNotifications: input.TelegramBackupNotifications, Destination: destination}
	if next == previous {
		return nil
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := (&SettingService{}).setString(zipTelegramSettingsKey, string(data)); err != nil {
		return err
	}
	first := destination != previous.Destination && config.enabled && config.token != "" && len(config.privateChatIDs()) != 0
	QueuePortableRecovery(first)
	return nil
}
