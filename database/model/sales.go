package model

// SalesPolicy opts a reseller into the new accounting rules. Existing profiles
// have no row and continue using their existing balance and workflows.
type SalesPolicy struct {
	UserId int    `json:"userId" gorm:"primaryKey;autoIncrement:false"`
	Mode   string `json:"mode"`
	Terms  uint8  `json:"terms"`
}

type SalesWallet struct {
	UserId  int    `json:"userId" gorm:"primaryKey;autoIncrement:false"`
	Unit    string `json:"unit" gorm:"primaryKey"`
	Balance int64  `json:"balance"`
	Funded  int64  `json:"funded"`
	Band    int    `json:"band"`
}

type SalesDomain struct {
	UserId    int    `json:"userId" gorm:"primaryKey;autoIncrement:false"`
	InboundId int    `json:"inboundId" gorm:"primaryKey;autoIncrement:false"`
	Host      string `json:"host"`
}

type ServiceOwnership struct {
	AccountId int `json:"accountId" gorm:"primaryKey;autoIncrement:false"`
	UserId    int `json:"userId" gorm:"index"`
}

type SoldService struct {
	AccountId     int    `json:"accountId" gorm:"primaryKey;autoIncrement:false"`
	UserId        int    `json:"userId" gorm:"index"`
	Mode          string `json:"mode"`
	LastBytes     int64  `json:"lastBytes"`
	DeviceLimit   int    `json:"deviceLimit"`
	Provisioning  bool   `json:"provisioning" gorm:"index"`
	ProvisionKey  string `json:"-"`
	DeletePending bool   `json:"deletePending" gorm:"index"`
	DeleteAfter   int64  `json:"-"`
	DeleteActor   int    `json:"-"`
	DeleteKey     string `json:"-"`
}

type ServiceShare struct {
	AccountId int      `json:"accountId" gorm:"primaryKey;autoIncrement:false"`
	Protocol  Protocol `json:"protocol" gorm:"primaryKey"`
	Paid      int64    `json:"paid"`
	Used      int64    `json:"used"`
}

// ServicePause tracks independent causes, and preserves the pre-freeze state.
type ServicePause struct {
	AccountId       int   `json:"accountId" gorm:"primaryKey;autoIncrement:false"`
	Causes          uint8 `json:"causes"`
	PauseClock      uint8 `json:"pauseClock"`
	RemainingMillis int64 `json:"remainingMillis"`
	WasEnabled      bool  `json:"wasEnabled"`
}

type OperatorFreeze struct {
	UserId     int  `json:"userId" gorm:"primaryKey;autoIncrement:false"`
	Services   bool `json:"services"`
	PauseClock bool `json:"pauseClock"`
	WasEnabled bool `json:"wasEnabled"`
}

type SalesOperation struct {
	ActorId   int    `json:"actorId" gorm:"primaryKey;autoIncrement:false"`
	Key       string `json:"key" gorm:"primaryKey"`
	Digest    string `json:"-"`
	Action    string `json:"action"`
	AccountId int    `json:"accountId"`
	Status    string `json:"status"`
	At        int64  `json:"at" gorm:"autoCreateTime:milli"`
}

type PanelEvent struct {
	Id        int64  `json:"id" gorm:"primaryKey"`
	At        int64  `json:"at" gorm:"index;autoCreateTime:milli"`
	ActorId   int    `json:"actorId" gorm:"index"`
	UserId    int    `json:"userId" gorm:"index"`
	AccountId int    `json:"accountId" gorm:"index"`
	Action    string `json:"action" gorm:"index"`
	Unit      string `json:"unit"`
	Before    int64  `json:"before"`
	After     int64  `json:"after"`
	Detail    string `json:"detail"`
}

type PanelAlert struct {
	Key      string `json:"key" gorm:"primaryKey"`
	Kind     string `json:"kind" gorm:"index"`
	UserId   int    `json:"userId" gorm:"index"`
	Unit     string `json:"unit"`
	Severity int    `json:"severity"`
	Detail   string `json:"detail"`
	At       int64  `json:"at"`
	Seen     bool   `json:"seen"`
	Occurrences int64 `json:"occurrences,omitempty" gorm:"not null;default:0"`
}
