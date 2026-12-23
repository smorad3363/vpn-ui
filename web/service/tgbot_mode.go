package service

import (
	"os"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v2/logger"
)

// telegramSendOnly allows operators to share a notification/backup token
// across panels while reserving getUpdates for at most one instance.
// The default preserves existing interactive bot behavior.
func telegramSendOnly() bool {
	value := strings.TrimSpace(os.Getenv("VPNUI_TELEGRAM_SEND_ONLY"))
	if value == "" {
		return false
	}
	enabled, err := strconv.ParseBool(value)
	if err != nil {
		logger.Warning("Invalid VPNUI_TELEGRAM_SEND_ONLY value; expected true or false")
		return false
	}
	return enabled
}
