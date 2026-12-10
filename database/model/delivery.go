package model

// DeliveryBot is deliberately separate from the panel's own Telegram bot.
// Ciphertext never enters any JSON response.
type DeliveryBot struct {
	ID int64 `json:"id" gorm:"primaryKey;autoIncrement:false"`
	Username string `json:"username"`
	Description string `json:"description"`
	Ciphertext []byte `json:"-"`
}

type DeliveryBinding struct {
	ID int `json:"id" gorm:"primaryKey"`
	ActorID int `json:"actorId" gorm:"uniqueIndex:delivery_actor_inbound"`
	InboundID int `json:"inboundId" gorm:"uniqueIndex:delivery_actor_inbound"`
	BotID int64 `json:"botId" gorm:"index"`
	Host string `json:"-"` // Legacy pending-job fallback only.
	Disabled bool `json:"disabled" gorm:"not null;default:false"`
	Transport string `json:"transport"`
	Revision string `json:"-"`
}

type DeliveryJob struct {
	ID string `json:"id" gorm:"primaryKey"`
	ActorID int `json:"actorId"`
	InboundID int `json:"inboundId"`
	BotID int64 `json:"botId" gorm:"index"`
	BindingRevision string `json:"-"`
	RequestHost string `json:"-"`
	Transport string `json:"transport"`
	SecondMessageID int64 `json:"-"`
	Email string `json:"email"`
	Recipient int64 `json:"-"`
	Identity string `json:"-"`
	State string `json:"state" gorm:"index:delivery_due"`
	Attempts int `json:"attempts"`
	NextAt int64 `json:"-" gorm:"index:delivery_due"`
	CreatedAt int64 `json:"createdAt" gorm:"autoCreateTime:milli"`
	UpdatedAt int64 `json:"updatedAt" gorm:"autoUpdateTime:milli"`
	MessageID int64 `json:"-"`
	Reason string `json:"reason"`
}
