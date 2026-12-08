package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/util/crypto"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	SalesAllocated = "allocated"
	SalesMetered   = "metered"
	SalesAccounts  = "accounts"
	SalesBytes     = "bytes"
)

const (
	pauseOperator uint8 = 1 << iota
	pauseManual
	pauseBalance
	pauseDelete
)

const salesMonth = int64(30 * 24 * time.Hour / time.Millisecond)

var salesMu sync.Mutex
var ErrSalesScope = errors.New("service is outside your access")
var ErrManagedService = errors.New("use the service sales controls for this account")
var ErrNoCredit = errors.New("insufficient credit")
var salesEmail = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@+-]{0,62}$`)
var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type SalesService struct{}

type SalesGrant struct {
	InboundId int    `json:"inboundId"`
	Host      string `json:"host"`
}

type SalesProfileForm struct {
	UserId     int              `json:"userId"`
	Username   string           `json:"username"`
	Password   string           `json:"password"`
	Nickname   string           `json:"nickname"`
	Enable     bool             `json:"enable"`
	TelegramID int64            `json:"telegramId"`
	Mode       string           `json:"mode"`
	Terms      uint8            `json:"terms"`
	Grants     []SalesGrant     `json:"grants"`
	Initial    map[string]int64 `json:"initial"`
	Reason     string           `json:"reason"`
}

type SalesProduct struct {
	InboundId   int            `json:"inboundId"`
	Protocol    model.Protocol `json:"protocol"`
	Remark      string         `json:"remark"`
	DeviceLimit int            `json:"deviceLimit"`
	LimitUnit   string         `json:"limitUnit"`
	Host        string         `json:"host"`
	Port        int            `json:"port"`
}

type SalesForm struct {
	Key       string                   `json:"key"`
	Email     string                   `json:"email"`
	Months    int                      `json:"months"`
	Inbounds  []int                    `json:"inbounds"`
	Allocated map[model.Protocol]int64 `json:"allocated"`
}

type SalesQuote struct {
	Unit        string         `json:"unit"`
	Charge      int64          `json:"charge"`
	Balance     int64          `json:"balance"`
	Expiry      int64          `json:"expiry"`
	DeviceLimit int            `json:"deviceLimit"`
	Products    []SalesProduct `json:"products"`
}

type SalesAccountView struct {
	AccountId   int                  `json:"accountId"`
	Email       string               `json:"email"`
	Mode        string               `json:"mode"`
	Status      string               `json:"status"`
	Expiry      int64                `json:"expiry"`
	Remaining   int64                `json:"remaining"`
	AllTime     int64                `json:"allTime"`
	DeviceLimit int                  `json:"deviceLimit"`
	SubID       string               `json:"subId"`
	Shares      []model.ServiceShare `json:"shares"`
	Inbounds    []int                `json:"inbounds"`
}

func activeSalesPolicy(tx *gorm.DB, userId int) (bool, error) {
	var count int64
	err := tx.Model(&model.SalesPolicy{}).Where("user_id = ?", userId).Count(&count).Error
	return count > 0, err
}

func UsesSalesPolicy(userId int) bool {
	exists, _ := activeSalesPolicy(database.GetDB(), userId)
	return exists
}

func ProtectManagedEmail(tx *gorm.DB, email string) error {
	var count int64
	err := tx.Table("sold_services").Joins("JOIN accounts ON accounts.id = sold_services.account_id").
		Where("LOWER(TRIM(accounts.email)) = ?", accountKey(email)).Count(&count).Error
	if err != nil {
		return err
	}
	if count != 0 {
		return ErrManagedService
	}
	return nil
}

func ManagedInbound(tx *gorm.DB, id int) (bool, error) {
	var count int64
	err := tx.Table("account_inbounds").Joins("JOIN sold_services ON sold_services.account_id = account_inbounds.account_id").
		Where("account_inbounds.inbound_id = ?", id).Count(&count).Error
	return count > 0, err
}

func validSalesMode(mode string) bool {
	return mode == SalesAllocated || mode == SalesMetered || mode == SalesAccounts
}

func validSalesHost(value string) (string, error) {
	host := strings.ToLower(strings.TrimSpace(value))
	if host == "" {
		return "", nil
	}
	if len(host) > 253 || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return "", errors.New("enter a hostname without a scheme, port or path")
	}
	for label := range strings.SplitSeq(host, ".") {
		if !domainLabel.MatchString(label) {
			return "", errors.New("invalid domain")
		}
	}
	return host, nil
}

func salesWrite(run func(*gorm.DB) error) error {
	salesMu.Lock()
	defer salesMu.Unlock()
	return database.GetDB().Transaction(run)
}

func saleEvent(tx *gorm.DB, actor, user, account int, action, unit string, before, after int64, detail string) error {
	return tx.Create(&model.PanelEvent{
		ActorId: actor, UserId: user, AccountId: account, Action: action,
		Unit: unit, Before: before, After: after, Detail: detail,
	}).Error
}

func setPanelAlert(tx *gorm.DB, alert model.PanelAlert) error {
	if alert.Severity == 0 {
		return tx.Delete(&model.PanelAlert{}, "key = ?", alert.Key).Error
	}
	alert.At = time.Now().UnixMilli()
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"severity", "detail", "at", "seen"}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "panel_alerts.severity <> excluded.severity OR panel_alerts.detail <> excluded.detail"},
		}},
	}).Create(&alert).Error
}

func walletBand(wallet model.SalesWallet) int {
	if wallet.Balance <= 0 {
		return 3
	}
	if wallet.Unit == SalesBytes {
		switch {
		case wallet.Funded > 0 && wallet.Balance <= wallet.Funded/10:
			return 2
		case wallet.Funded > 0 && wallet.Balance <= wallet.Funded/5:
			return 1
		}
		return 0
	}
	if wallet.Balance <= 1 {
		return 2
	}
	if wallet.Balance <= 3 {
		return 1
	}
	return 0
}

func loadSalesWallet(tx *gorm.DB, id int, unit string) (model.SalesWallet, error) {
	wallet := model.SalesWallet{UserId: id, Unit: unit}
	err := tx.Where("user_id = ? AND unit = ?", id, unit).Take(&wallet).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = nil
	}
	return wallet, err
}

func changeSalesWallet(tx *gorm.DB, actor, user, account int, unit string, delta int64, action, reason string, debt bool) error {
	wallet, err := loadSalesWallet(tx, user, unit)
	if err != nil {
		return err
	}
	before := wallet.Balance
	if delta >= 0 && before > math.MaxInt64-delta ||
		delta < 0 && before < math.MinInt64-delta {
		return errors.New("credit is outside supported range")
	}
	wallet.Balance += delta
	if !debt && wallet.Balance < 0 && delta < 0 {
		return ErrNoCredit
	}
	if (action == "fund" || action == "correction") && delta > 0 {
		wallet.Funded = max(wallet.Balance, 0)
	}
	wallet.Band = walletBand(wallet)
	if err := tx.Save(&wallet).Error; err != nil {
		return err
	}
	if err := setPanelAlert(tx, model.PanelAlert{
		Key: fmt.Sprintf("balance/%d/%s", user, unit), Kind: "balance",
		UserId: user, Unit: unit, Severity: wallet.Band, Detail: strconv.Itoa(wallet.Band),
	}); err != nil {
		return err
	}
	return saleEvent(tx, actor, user, account, action, unit, before, wallet.Balance, reason)
}

func salesRequest(tx *gorm.DB, actor int, key, action string, input any) (*model.SalesOperation, bool, error) {
	if _, err := uuid.Parse(key); err != nil || len(key) != 36 {
		return nil, false, errors.New("operation key must be a UUID")
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, false, err
	}
	digest := sha256.Sum256(data)
	operation := &model.SalesOperation{
		ActorId: actor, Key: key, Action: action, Digest: hex.EncodeToString(digest[:]), Status: "recorded",
	}
	saved := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(operation)
	if saved.Error != nil {
		return nil, false, saved.Error
	}
	if saved.RowsAffected == 1 {
		return operation, true, nil
	}
	var existing model.SalesOperation
	if err := tx.Where("actor_id = ? AND key = ?", actor, key).Take(&existing).Error; err != nil {
		return nil, false, err
	}
	if existing.Action != action || existing.Digest != operation.Digest {
		return nil, false, errors.New("operation key was used for a different request")
	}
	return &existing, false, nil
}

func checkSalesActor(tx *gorm.DB, actor *model.User, root bool) error {
	if actor == nil || root && !actor.IsSuperAdmin {
		return ErrSalesScope
	}
	var fresh model.User
	if err := tx.Where("id = ? AND enable = ?", actor.Id, true).Take(&fresh).Error; err != nil {
		return ErrSalesScope
	}
	if root && !fresh.IsSuperAdmin || fresh.IsReseller != actor.IsReseller {
		return ErrSalesScope
	}
	return nil
}

func describeSalesProduct(inbound model.Inbound, host string) SalesProduct {
	product := SalesProduct{InboundId: inbound.Id, Protocol: inbound.Protocol, Remark: inbound.Remark, Host: host, Port: inbound.Port}
	var values map[string]json.RawMessage
	if json.Unmarshal([]byte(inbound.Settings), &values) != nil {
		return product
	}
	// The first advertised endpoint is used in the operator's preview.
	// Exporters still render every valid endpoint using its original port.
	var proxies []model.ClientExternalProxy
	_ = json.Unmarshal(values["externalProxy"], &proxies)
	if len(proxies) == 0 {
		var stream struct {
			ExternalProxy []model.ClientExternalProxy `json:"externalProxy"`
		}
		_ = json.Unmarshal([]byte(inbound.StreamSettings), &stream)
		proxies = stream.ExternalProxy
	}
	for _, proxy := range proxies {
		if proxy.Dest == "" {
			continue
		}
		if proxy.Port > 0 {
			product.Port = proxy.Port
		}
		break
	}
	switch inbound.Protocol {
	case model.WGC, model.AWG:
		product.DeviceLimit = wgcDecodeUserLimit(values)
		product.LimitUnit = "device"
	case model.L2TP, model.PPTP, model.OPENVPN, model.OPENCONNECT, model.SSTP, model.IKEV2:
		product.DeviceLimit = decodeUserLimit(values)
		product.LimitUnit = "session"
	case model.SSH:
		product.DeviceLimit = decodeUserLimit(values)
		product.LimitUnit = "ip"
	}
	// The zero form option is labelled unlimited. Only advertise count sales
	// when there is a known fixed limit or a documented legacy default.
	var setting int
	if values["userLimit"] != nil && json.Unmarshal(values["userLimit"], &setting) == nil && setting <= 0 {
		product.DeviceLimit = 0
		product.LimitUnit = ""
	}
	return product
}

func salesProducts(tx *gorm.DB, user int, root bool) ([]SalesProduct, []model.Inbound, error) {
	var inbounds []model.Inbound
	q := tx.Model(&model.Inbound{}).Order("inbounds.protocol, inbounds.id")
	if !root {
		q = q.Joins("JOIN inbound_accesses ON inbound_accesses.inbound_id = inbounds.id").
			Where("inbound_accesses.user_id = ? AND inbounds.enable = ?", user, true)
	}
	if err := q.Find(&inbounds).Error; err != nil {
		return nil, nil, err
	}
	var domains []model.SalesDomain
	if err := tx.Where("user_id = ?", user).Find(&domains).Error; err != nil {
		return nil, nil, err
	}
	hosts := make(map[int]string, len(domains))
	for _, domain := range domains {
		hosts[domain.InboundId] = domain.Host
	}
	products := make([]SalesProduct, 0, len(inbounds))
	for _, inbound := range inbounds {
		products = append(products, describeSalesProduct(inbound, hosts[inbound.Id]))
	}
	return products, inbounds, nil
}

func (SalesService) Products(actor *model.User, user int) ([]SalesProduct, error) {
	if actor == nil || actor.Id != user && !actor.IsSuperAdmin {
		return nil, ErrSalesScope
	}
	products, _, err := salesProducts(database.GetDB(), user, actor.IsSuperAdmin)
	return products, err
}

func (SalesService) SaveProfile(actor *model.User, form SalesProfileForm) (int, error) {
	if actor == nil || !actor.IsSuperAdmin {
		return 0, ErrSalesScope
	}
	form.Username = normalizeUsername(form.Username)
	if form.Username == "" || !validSalesMode(form.Mode) || form.Terms == 0 || form.Terms > 7 || len(form.Grants) == 0 {
		return 0, errors.New("username, billing mode, terms and inbound grants are required")
	}
	if form.UserId == 0 && form.Password == "" {
		return 0, errors.New("password is required")
	}
	if form.UserId != 0 && len(form.Initial) != 0 {
		return 0, errors.New("use a credit adjustment for an existing reseller")
	}
	if len(form.Reason) > 240 {
		return 0, errors.New("reason is too long")
	}
	var hash string
	if form.Password != "" {
		var err error
		hash, err = crypto.HashPasswordAsBcrypt(form.Password)
		if err != nil {
			return 0, err
		}
	}
	var user model.User
	err := salesWrite(func(tx *gorm.DB) error {
		if err := checkSalesActor(tx, actor, true); err != nil {
			return err
		}
		allowed := map[int]bool{}
		units := map[string]bool{}
		if form.Mode != SalesAccounts {
			units[SalesBytes] = true
		}
		for i, grant := range form.Grants {
			if allowed[grant.InboundId] {
				return errors.New("duplicate inbound grant")
			}
			allowed[grant.InboundId] = true
			host, err := validSalesHost(grant.Host)
			if err != nil {
				return err
			}
			form.Grants[i].Host = host
			var inbound model.Inbound
			if err := tx.Take(&inbound, grant.InboundId).Error; err != nil {
				return errors.New("inbound does not exist")
			}
			if form.Mode == SalesAccounts && describeSalesProduct(inbound, host).DeviceLimit > 0 {
				units[string(inbound.Protocol)] = true
			}
		}
		for unit, balance := range form.Initial {
			if !units[unit] || balance < 0 {
				return errors.New("invalid initial wallet amount")
			}
		}
		var admin AdminService
		taken, err := admin.usernameTaken(tx, form.Username, form.UserId)
		if err != nil {
			return err
		}
		if taken {
			return ErrResellerNameTaken
		}
		if form.TelegramID != 0 {
			var used int64
			if err := tx.Model(&model.ResellerProfile{}).Where("telegram_id = ? AND user_id <> ?", form.TelegramID, form.UserId).
				Count(&used).Error; err != nil {
				return err
			}
			if used > 0 {
				return errors.New("this Telegram account is already assigned")
			}
		}
		if form.UserId == 0 {
			user = model.User{Username: form.Username, Password: hash, Nickname: form.Nickname, IsReseller: true, Enable: true}
			if err := tx.Create(&user).Error; err != nil {
				return err
			}
			if err := tx.Create(&model.ResellerProfile{UserId: user.Id, CreatedBy: actor.Id, TelegramID: form.TelegramID}).Error; err != nil {
				return err
			}
		} else if err := tx.Where("id = ? AND is_reseller = ?", form.UserId, true).Take(&user).Error; err != nil {
			return ErrSalesScope
		}
		var frozen int64
		if err := tx.Model(&model.OperatorFreeze{}).Where("user_id = ?", user.Id).Count(&frozen).Error; err != nil {
			return err
		}
		updates := map[string]any{"username": form.Username, "nickname": form.Nickname, "enable": form.Enable && frozen == 0}
		if hash != "" {
			updates["password"] = hash
		}
		if err := tx.Model(&user).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.ResellerProfile{}).Where("user_id = ?", user.Id).Updates(map[string]any{
			"telegram_id": form.TelegramID, "allow_external_proxy": false, "allow_overview": false,
			"allow_overview_manage": false,
		}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", user.Id).Delete(&model.InboundAccess{}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", user.Id).Delete(&model.SalesDomain{}).Error; err != nil {
			return err
		}
		for _, grant := range form.Grants {
			if err := tx.Create(&model.InboundAccess{UserId: user.Id, InboundId: grant.InboundId}).Error; err != nil {
				return err
			}
			if grant.Host != "" {
				if err := tx.Create(&model.SalesDomain{UserId: user.Id, InboundId: grant.InboundId, Host: grant.Host}).Error; err != nil {
					return err
				}
			}
		}
		policy := model.SalesPolicy{UserId: user.Id, Mode: form.Mode, Terms: form.Terms}
		if err := tx.Save(&policy).Error; err != nil {
			return err
		}
		for unit := range units {
			wallet, err := loadSalesWallet(tx, user.Id, unit)
			if err != nil {
				return err
			}
			if form.UserId == 0 || wallet.Funded == 0 && wallet.Balance == 0 {
				if err := changeSalesWallet(tx, actor.Id, user.Id, 0, unit, form.Initial[unit], "fund", form.Reason, false); err != nil {
					return err
				}
			}
		}
		return saleEvent(tx, actor.Id, user.Id, 0, "reseller-policy", form.Mode, 0, int64(form.Terms), form.Reason)
	})
	return user.Id, err
}

func (SalesService) Wallets(actor *model.User, user int) ([]model.SalesWallet, error) {
	if actor == nil || actor.Id != user && !actor.IsSuperAdmin {
		return nil, ErrSalesScope
	}
	var wallets []model.SalesWallet
	err := database.GetDB().Where("user_id = ?", user).Order("unit").Find(&wallets).Error
	return wallets, err
}

func (SalesService) Policy(user int) (model.SalesPolicy, error) {
	var policy model.SalesPolicy
	err := database.GetDB().Take(&policy, "user_id = ?", user).Error
	return policy, err
}

type CreditChange struct {
	Key    string `json:"key"`
	UserId int    `json:"userId"`
	Unit   string `json:"unit"`
	Delta  int64  `json:"delta"`
	Reason string `json:"reason"`
}

func (SalesService) AdjustCredit(actor *model.User, change CreditChange) error {
	return salesWrite(func(tx *gorm.DB) error {
		if err := checkSalesActor(tx, actor, true); err != nil {
			return err
		}
		if change.Delta == 0 || strings.TrimSpace(change.Reason) == "" || len(change.Reason) > 240 {
			return errors.New("credit amount and reason are required")
		}
		operation, fresh, err := salesRequest(tx, actor.Id, change.Key, "correction", change)
		if err != nil || !fresh {
			return err
		}
		var wallet model.SalesWallet
		if err := tx.Where("user_id = ? AND unit = ?", change.UserId, change.Unit).Take(&wallet).Error; err != nil {
			return errors.New("wallet does not exist")
		}
		if err := changeSalesWallet(tx, actor.Id, change.UserId, 0, change.Unit, change.Delta, "correction", change.Reason, false); err != nil {
			return err
		}
		operation.Status = "complete"
		return tx.Save(operation).Error
	})
}

func salesQuote(tx *gorm.DB, actor *model.User, form SalesForm, mode string) (SalesQuote, error) {
	var quote SalesQuote
	if err := checkSalesActor(tx, actor, false); err != nil || !actor.IsReseller {
		return quote, ErrSalesScope
	}
	var policy model.SalesPolicy
	if err := tx.Take(&policy, "user_id = ?", actor.Id).Error; err != nil {
		return quote, err
	}
	if mode == "" {
		mode = policy.Mode
	}
	if form.Months < 1 || form.Months > 3 || policy.Terms&(1<<(form.Months-1)) == 0 {
		return quote, errors.New("this term is not available")
	}
	if len(form.Inbounds) < 1 || len(form.Inbounds) > 32 {
		return quote, errors.New("choose at least one inbound")
	}
	all, _, err := salesProducts(tx, actor.Id, false)
	if err != nil {
		return quote, err
	}
	byId := make(map[int]SalesProduct, len(all))
	for _, product := range all {
		byId[product.InboundId] = product
	}
	ids := map[int]bool{}
	protocols := map[model.Protocol]int{}
	coreProtocols := map[model.Protocol]bool{}
	for _, id := range form.Inbounds {
		product, ok := byId[id]
		if !ok || ids[id] {
			return quote, errors.New("invalid or duplicate inbound")
		}
		if !salesClientProtocol(product.Protocol) {
			return quote, errors.New("this inbound has no supported account credentials")
		}
		ids[id] = true
		protocols[product.Protocol]++
		if !isVpnProtocol(product.Protocol) {
			coreProtocols[product.Protocol] = true
		}
		quote.Products = append(quote.Products, product)
	}
	quote.Unit = SalesBytes
	switch mode {
	case SalesAccounts:
		if len(quote.Products) != 1 || quote.Products[0].DeviceLimit <= 0 || len(form.Allocated) != 0 {
			return quote, errors.New("account plans require a single inbound with a fixed connection limit")
		}
		quote.DeviceLimit = quote.Products[0].DeviceLimit
		quote.Unit = string(quote.Products[0].Protocol)
		quote.Charge = int64(form.Months)
	case SalesAllocated:
		if len(coreProtocols) > 1 {
			return quote, errors.New("these protocols share a traffic counter and cannot have separate caps")
		}
		if len(form.Allocated) != len(protocols) {
			return quote, errors.New("set the volume for each selected protocol")
		}
		for protocol := range protocols {
			n := form.Allocated[protocol]
			if n <= 0 || n > math.MaxInt64-quote.Charge {
				return quote, errors.New("invalid protocol volume")
			}
			quote.Charge += n
		}
	case SalesMetered:
		if len(form.Allocated) != 0 {
			return quote, errors.New("metered plans are charged by usage")
		}
	default:
		return quote, errors.New("invalid sales mode")
	}
	wallet, err := loadSalesWallet(tx, actor.Id, quote.Unit)
	if err != nil {
		return quote, err
	}
	if wallet.Balance < quote.Charge || mode == SalesMetered && wallet.Balance <= 0 {
		return quote, ErrNoCredit
	}
	quote.Balance = wallet.Balance - quote.Charge
	quote.Expiry = time.Now().UnixMilli() + int64(form.Months)*salesMonth
	return quote, nil
}

func salesClientProtocol(protocol model.Protocol) bool {
	switch protocol {
	case model.VMESS, model.VLESS, model.Trojan, model.Shadowsocks, model.ANYTLS, model.NAIVE,
		model.TUIC, model.Hysteria, model.Hysteria2, model.L2TP, model.PPTP, model.OPENVPN,
		model.OPENCONNECT, model.IKEV2, model.SSTP, model.SSH, model.MTPROTO, model.WGC,
		model.AWG, model.GRE, model.WireGuard:
		return true
	}
	return false
}

func (SalesService) Quote(actor *model.User, form SalesForm) (SalesQuote, error) {
	return salesQuote(database.GetDB(), actor, form, "")
}

func (SalesService) Create(actor *model.User, form SalesForm) (*model.SalesOperation, []int, error) {
	var operation *model.SalesOperation
	var touched []int
	err := salesWrite(func(tx *gorm.DB) error {
		if err := checkSalesActor(tx, actor, false); err != nil || !actor.IsReseller {
			return ErrSalesScope
		}
		form.Email = strings.TrimSpace(form.Email)
		if !salesEmail.MatchString(form.Email) {
			return errors.New("use 1–63 letters, digits or ._@+- for the account name")
		}
		var fresh bool
		var err error
		operation, fresh, err = salesRequest(tx, actor.Id, form.Key, "sale", form)
		if err != nil || !fresh {
			return err
		}
		var policy model.SalesPolicy
		if err := tx.Take(&policy, "user_id = ?", actor.Id).Error; err != nil {
			return err
		}
		quote, err := salesQuote(tx, actor, form, policy.Mode)
		if err != nil {
			return err
		}
		var existing int64
		if err := tx.Model(&xray.ClientTraffic{}).Where("LOWER(TRIM(email)) = ?", accountKey(form.Email)).Count(&existing).Error; err != nil {
			return err
		}
		if existing != 0 {
			return errors.New("account name already exists")
		}
		if err := tx.Model(&model.Account{}).Where("LOWER(TRIM(email)) = ?", accountKey(form.Email)).Count(&existing).Error; err != nil {
			return err
		}
		if existing != 0 {
			return errors.New("account name already exists")
		}
		account := model.Account{Email: form.Email, SubID: uuid.NewString(), ExpiryTime: quote.Expiry}
		if err := tx.Create(&account).Error; err != nil {
			return err
		}
		method := "sale"
		if quote.Charge != 0 {
			method = "reserve"
			if err := changeSalesWallet(tx, actor.Id, actor.Id, account.Id, quote.Unit, -quote.Charge, method, "", false); err != nil {
				return err
			}
		} else if err := saleEvent(tx, actor.Id, actor.Id, account.Id, method, quote.Unit, 0, 0, ""); err != nil {
			return err
		}
		if err := tx.Create(&model.ServiceOwnership{AccountId: account.Id, UserId: actor.Id}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.SoldService{
			AccountId: account.Id, UserId: actor.Id, Mode: policy.Mode, DeviceLimit: quote.DeviceLimit,
			Provisioning: true, ProvisionKey: operation.Key,
		}).Error; err != nil {
			return err
		}
		// Keep the existing read-side ownership and API response shape. Sale
		// credits live exclusively in SalesWallet.
		if err := tx.Create(&model.ResellerClient{Email: account.Email, UserId: actor.Id, InboundId: form.Inbounds[0]}).Error; err != nil {
			return err
		}
		traffic := xray.ClientTraffic{Email: account.Email, InboundId: form.Inbounds[0], ExpiryTime: account.ExpiryTime}
		if err := tx.Create(&traffic).Error; err != nil {
			return err
		}
		for protocol, paid := range form.Allocated {
			if err := tx.Create(&model.ServiceShare{AccountId: account.Id, Protocol: protocol, Paid: paid}).Error; err != nil {
				return err
			}
		}
		var accounts AccountService
		if err := accounts.SetMemberships(tx, account.Id, form.Inbounds); err != nil {
			return err
		}
		touched, err = accounts.ProjectAccount(tx, account.Id)
		if err != nil {
			return err
		}
		operation.AccountId = account.Id
		operation.Status = "preparing"
		return tx.Save(operation).Error
	})
	return operation, touched, err
}

func salesMembershipIds(tx *gorm.DB, account int) ([]int, error) {
	var ids []int
	err := tx.Model(&model.AccountInbound{}).Where("account_id = ?", account).Order("inbound_id").
		Pluck("inbound_id", &ids).Error
	return ids, err
}

func setSalesAccount(tx *gorm.DB, account *model.Account, enabled bool, expiry int64) ([]int, error) {
	if err := tx.Model(account).Updates(map[string]any{"enable": enabled, "expiry_time": expiry}).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&xray.ClientTraffic{}).Where("email = ?", account.Email).
		Updates(map[string]any{"enable": enabled, "expiry_time": expiry}).Error; err != nil {
		return nil, err
	}
	var accounts AccountService
	return accounts.ProjectAccount(tx, account.Id)
}

func (SalesService) Accounts(actor *model.User, user int) ([]SalesAccountView, error) {
	if actor == nil || actor.Id != user && !actor.IsSuperAdmin {
		return nil, ErrSalesScope
	}
	tx := database.GetDB()
	var sold []model.SoldService
	if err := tx.Where("user_id = ?", user).Order("account_id DESC").Find(&sold).Error; err != nil {
		return nil, err
	}
	views := make([]SalesAccountView, 0, len(sold))
	for _, item := range sold {
		var account model.Account
		if err := tx.Take(&account, item.AccountId).Error; err != nil {
			return nil, err
		}
		var traffic xray.ClientTraffic
		if err := tx.Where("email = ?", account.Email).Take(&traffic).Error; err != nil {
			return nil, err
		}
		view := SalesAccountView{AccountId: account.Id, Email: account.Email, Mode: item.Mode,
			Expiry: account.ExpiryTime, AllTime: traffic.AllTime, DeviceLimit: item.DeviceLimit, Status: "active"}
		switch {
		case item.DeletePending:
			view.Status = "settling"
		case item.Provisioning:
			view.Status = "preparing"
		case account.ExpiryTime > 0 && account.ExpiryTime <= time.Now().UnixMilli():
			view.Status = "expired"
		case !account.Enable:
			view.Status = "paused"
		}
		if !item.Provisioning && !item.DeletePending {
			view.SubID = account.SubID
		}
		if err := tx.Model(&model.ServicePause{}).Where("account_id = ?", account.Id).
			Pluck("remaining_millis", &view.Remaining).Error; err != nil {
			return nil, err
		}
		if err := tx.Where("account_id = ?", item.AccountId).Find(&view.Shares).Error; err != nil {
			return nil, err
		}
		var err error
		view.Inbounds, err = salesMembershipIds(tx, item.AccountId)
		if err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}

func appendSalesTouched(ids []int, changes ...int) []int {
	for _, id := range changes {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}
