package model

// DeliveryBot is deliberately separate from the panel's own Telegram bot.
// Ciphertext never enters any JSON response.
type DeliveryBot struct {
	ID          int64  `json:"id" gorm:"primaryKey;autoIncrement:false"`
	Username    string `json:"username"`
	Description string `json:"description"`
	Ciphertext  []byte `json:"-"`
}

type DeliveryBinding struct {
	ID        int    `json:"id" gorm:"primaryKey"`
	ActorID   int    `json:"actorId" gorm:"uniqueIndex:delivery_actor_inbound_domain"`
	InboundID int    `json:"inboundId" gorm:"uniqueIndex:delivery_actor_inbound_domain"`
	BotID     int64  `json:"botId" gorm:"index"`
	Host      string `json:"-"` // Legacy pending-job fallback only.
	Domain    string `json:"domain" gorm:"not null;default:'';uniqueIndex:delivery_actor_inbound_domain"`
	Disabled  bool   `json:"disabled" gorm:"not null;default:false"`
	Transport string `json:"transport"`
	Revision  string `json:"-"`
}

// Domain routes are additive. Older binaries retain their original table and index.
func (DeliveryBinding) TableName() string { return "delivery_routes" }

type DeliveryJob struct {
	ID              string `json:"id" gorm:"primaryKey"`
	ActorID         int    `json:"actorId"`
	InboundID       int    `json:"inboundId"`
	BotID           int64  `json:"botId" gorm:"index"`
	BindingRevision string `json:"-"`
	RequestHost     string `json:"requestHost"`
	ProfileHost     string `json:"-"`
	Transport       string `json:"transport"`
	SecondMessageID int64  `json:"-"`
	Email           string `json:"email"`
	Recipient       int64  `json:"-"`
	Identity        string `json:"-"`
	State           string `json:"state" gorm:"index:delivery_due"`
	Attempts        int    `json:"attempts"`
	RetryBase       int    `json:"-"`
	RetryAt         int64  `json:"-"`
	ManualRetries   int    `json:"manualRetries"`
	NextAt          int64  `json:"-" gorm:"index:delivery_due"`
	CreatedAt       int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
	UpdatedAt       int64  `json:"updatedAt" gorm:"autoUpdateTime:milli"`
	MessageID       int64  `json:"-"`
	Reason          string `json:"reason"`
}

// AccountSalesOrigin is immutable creation provenance, separate from delivery attempts.
type AccountSalesOrigin struct {
	AccountID        int    `gorm:"primaryKey;autoIncrement:false"`
	AccountCreatedAt int64  `gorm:"not null"`
	BotID            int64  `gorm:"index;not null"`
	BotUsername      string `gorm:"not null"`
	RequestHost      string `gorm:"not null"`
}
