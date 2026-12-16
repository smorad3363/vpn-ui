package controller

import (
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/web/service"
	"github.com/mhsanaei/3x-ui/v2/web/session"
	"github.com/skip2/go-qrcode"
	"gorm.io/gorm"
)

type SalesController struct {
	sales service.SalesService
}

var salesRuntimeMu sync.Mutex

func NewSalesController(panel *gin.RouterGroup) {
	a := &SalesController{}
	group := panel.Group("/sales")
	group.GET("", a.page)
	group.GET("/me", a.me)
	group.GET("/config/:id", a.config)
	group.GET("/codes/:id", a.codes)
	group.POST("/quote", a.quote)
	group.POST("/create", a.create)
	group.GET("/operation/:key", a.operation)
	group.POST("/action", a.action)

	root := group.Group("", requireSuperAdmin())
	root.GET("/operators", a.operators)
	root.GET("/profile/:id", a.profile)
	root.POST("/profile", a.saveProfile)
	root.POST("/credit", a.adjust)
	root.GET("/freeze/:id", a.freezePreview)
	root.POST("/freeze", a.freeze)
	root.POST("/owner", a.assignOwner)
	registerDeliveryRoutes(root)
	root.GET("/alerts", a.alerts)
	root.POST("/seen", a.seen)
	root.GET("/events", a.events)
	root.GET("/requests", a.requests)
	root.GET("/requests/detail-settings", a.apiDetailSettings)
	root.POST("/requests/detail-settings", a.saveAPIDetailSettings)
	root.GET("/recovery", a.recoveryStatus)
	root.POST("/recovery/settings", a.recoverySettings)
	root.POST("/recovery/run", a.recoveryRun)
	root.GET("/recovery/download/:id", a.recoveryDownload)
}

func redirectSalesPage(c *gin.Context) bool {
	user := session.GetLoginUser(c)
	if user == nil || !user.IsReseller || !service.UsesSalesPolicy(user.Id) {
		return false
	}
	c.Redirect(http.StatusTemporaryRedirect, c.GetString("base_path")+"panel/sales")
	return true
}

func (a *SalesController) page(c *gin.Context) {
	user := session.GetLoginUser(c)
	if !user.IsSuperAdmin && (!user.IsReseller || !service.UsesSalesPolicy(user.Id)) {
		c.Status(http.StatusNotFound)
		return
	}
	html(c, "sales.html", "sales.title", nil)
}

func bindSales(c *gin.Context, data any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
	if c.ContentType() != "application/json" {
		jsonMsg(c, "", errors.New("application/json is required"))
		return false
	}
	if err := c.ShouldBindJSON(data); err != nil {
		jsonMsg(c, "", errors.New("invalid request"))
		return false
	}
	return true
}

func subscriptionURL(c *gin.Context, subId string) string {
	if subId == "" {
		return ""
	}
	var settings service.SettingService
	active, _ := settings.GetSubEnable()
	if !active {
		return ""
	}
	if base, _ := settings.GetSubURI(); base != "" {
		u, err := url.Parse(base)
		if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return u.JoinPath(subId).String()
		}
	}
	domain, _ := settings.GetSubDomain()
	if domain == "" {
		domain = browserHost(c)
	}
	port, _ := settings.GetSubPort()
	path, _ := settings.GetSubPath()
	cert, _ := settings.GetSubCertFile()
	scheme := "http"
	if cert != "" {
		scheme = "https"
	}
	if domain == "" || port <= 0 {
		return ""
	}
	u := url.URL{Scheme: scheme, Host: net.JoinHostPort(domain, strconv.Itoa(port)), Path: strings.TrimRight(path, "/") + "/" + subId}
	return u.String()
}

func (a *SalesController) accountViews(c *gin.Context, user *model.User, id int) ([]gin.H, error) {
	accounts, err := a.sales.Accounts(user, id)
	if err != nil {
		return nil, err
	}
	views := make([]gin.H, 0, len(accounts))
	for _, account := range accounts {
		views = append(views, gin.H{"account": account, "subscription": subscriptionURL(c, account.SubID)})
	}
	return views, nil
}

func (a *SalesController) me(c *gin.Context) {
	user := session.GetLoginUser(c)
	policy, err := a.sales.Policy(user.Id)
	if err != nil {
		jsonMsg(c, "", service.ErrSalesScope)
		return
	}
	wallets, err := a.sales.Wallets(user, user.Id)
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	products, err := a.sales.Products(user, user.Id)
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	accounts, err := a.accountViews(c, user, user.Id)
	jsonObj(c, gin.H{"policy": policy, "wallets": wallets, "products": products, "accounts": accounts}, err)
}

func (a *SalesController) quote(c *gin.Context) {
	var form service.SalesForm
	if bindSales(c, &form) {
		value, err := a.sales.Quote(session.GetLoginUser(c), form)
		jsonObj(c, value, err)
	}
}

func (a *SalesController) create(c *gin.Context) {
	var form service.SalesForm
	if bindSales(c, &form) {
		operation, _, err := a.sales.Create(session.GetLoginUser(c), form)
		jsonObj(c, operation, err)
	}
}

func (a *SalesController) operation(c *gin.Context) {
	value, err := a.sales.Operation(session.GetLoginUser(c), c.Param("key"))
	jsonObj(c, value, err)
}

func (a *SalesController) action(c *gin.Context) {
	var form service.SalesServiceAction
	if !bindSales(c, &form) {
		return
	}
	op, inbounds, err := a.sales.AccountAction(session.GetLoginUser(c), form)
	if err == nil && len(inbounds) > 0 {
		var runtime InboundController
		go runtime.reconcileForInbounds(inbounds, true)
	}
	jsonObj(c, op, err)
}

func (a *SalesController) operators(c *gin.Context) {
	tx := database.GetDB()
	var users []model.User
	if err := tx.Where("is_super_admin = ?", false).Order("username").Find(&users).Error; err != nil {
		jsonMsg(c, "", err)
		return
	}
	var policies []model.SalesPolicy
	if err := tx.Find(&policies).Error; err != nil {
		jsonMsg(c, "", err)
		return
	}
	var freezes []model.OperatorFreeze
	if err := tx.Find(&freezes).Error; err != nil {
		jsonMsg(c, "", err)
		return
	}
	jsonObj(c, gin.H{"users": users, "policies": policies, "freezes": freezes}, nil)
}

func (a *SalesController) profile(c *gin.Context) {
	user := session.GetLoginUser(c)
	id, _ := strconv.Atoi(c.Param("id"))
	products, err := a.sales.Products(user, id)
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	data := gin.H{"products": products}
	if id == 0 {
		jsonObj(c, data, nil)
		return
	}
	var target model.User
	if err := database.GetDB().Where("id = ? AND is_reseller = ?", id, true).Take(&target).Error; err != nil {
		jsonMsg(c, "", service.ErrSalesScope)
		return
	}
	var grants []model.InboundAccess
	if err := database.GetDB().Where("user_id = ?", id).Find(&grants).Error; err != nil {
		jsonMsg(c, "", err)
		return
	}
	var legacy service.ResellerService
	profile, err := legacy.ProfileFor(id)
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	policy, _ := a.sales.Policy(id)
	wallets, err := a.sales.Wallets(user, id)
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	accounts, err := a.accountViews(c, user, id)
	data["user"], data["policy"], data["grants"] = target, policy, grants
	data["telegramId"], data["wallets"], data["accounts"] = profile.TelegramID, wallets, accounts
	jsonObj(c, data, err)
}

func (a *SalesController) saveProfile(c *gin.Context) {
	var form service.SalesProfileForm
	if bindSales(c, &form) {
		id, err := a.sales.SaveProfile(session.GetLoginUser(c), form)
		jsonObj(c, gin.H{"userId": id}, err)
	}
}

func (a *SalesController) adjust(c *gin.Context) {
	var form service.CreditChange
	if bindSales(c, &form) {
		err := a.sales.AdjustCredit(session.GetLoginUser(c), form)
		jsonMsg(c, "", err)
	}
}

func (a *SalesController) freezePreview(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	count, err := a.sales.FreezeCount(session.GetLoginUser(c), id)
	jsonObj(c, gin.H{"count": count}, err)
}

func (a *SalesController) freeze(c *gin.Context) {
	var form service.OperatorFreezeForm
	if !bindSales(c, &form) {
		return
	}
	inbounds, err := a.sales.FreezeOperator(session.GetLoginUser(c), form)
	if err == nil && len(inbounds) > 0 {
		var runtime InboundController
		go runtime.reconcileForInbounds(inbounds, true)
	}
	jsonMsg(c, "", err)
}

func (a *SalesController) assignOwner(c *gin.Context) {
	var form struct {
		AccountId int    `json:"accountId"`
		UserId    int    `json:"userId"`
		Reason    string `json:"reason"`
	}
	if bindSales(c, &form) {
		jsonMsg(c, "", a.sales.AssignOwner(session.GetLoginUser(c), form.AccountId, form.UserId, form.Reason))
	}
}

func (a *SalesController) alerts(c *gin.Context) {
	var alerts []model.PanelAlert
	var unreadCount, archiveCount, criticalUnread int64
	view := c.Query("view")
	page, _ := strconv.Atoi(c.Query("page"))
	if page < 1 { page = 1 }
	const pageSize = 50
	if view != "" && view != "unread" && view != "archive" {
		jsonMsg(c, "", errors.New("invalid alert view"))
		return
	}
	err := database.GetDB().Transaction(func(tx *gorm.DB) error {
		unread := func() *gorm.DB { return tx.Model(&model.PanelAlert{}).Where("(seen = ? OR seen IS NULL)", false) }
		if err := unread().Count(&unreadCount).Error; err != nil { return err }
		if err := unread().Where("severity >= ?", 4).Count(&criticalUnread).Error; err != nil { return err }
		if err := tx.Model(&model.PanelAlert{}).Where("seen = ?", true).Count(&archiveCount).Error; err != nil { return err }
		query := tx.Model(&model.PanelAlert{})
		// Keep the existing unfiltered endpoint contract for other callers.
		if view == "" { return query.Order("severity DESC, at DESC, key ASC").Limit(300).Find(&alerts).Error }
		total := unreadCount
		if view == "archive" {
			query = query.Where("seen = ?", true)
			total = archiveCount
		} else {
			query = query.Where("(seen = ? OR seen IS NULL)", false)
		}
		lastPage := int((total+pageSize-1)/pageSize)
		if lastPage < 1 { lastPage = 1 }
		if page > lastPage { page = lastPage }
		if view == "archive" { query = query.Order("at DESC, key ASC") } else { query = query.Order("severity DESC, at DESC, key ASC") }
		return query.Offset((page-1)*pageSize).Limit(pageSize).Find(&alerts).Error
	})
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	var users []model.User
	if err := database.GetDB().Select("id", "username").Find(&users).Error; err != nil {
		jsonMsg(c, "", err)
		return
	}
	names := make(map[int]string, len(users))
	for _, user := range users {
		names[user.Id] = user.Username
	}
	var wallets []model.SalesWallet
	if err := database.GetDB().Where("band > 0").Find(&wallets).Error; err != nil {
		jsonMsg(c, "", err)
		return
	}
	delivery, err := service.DeliveryAlertDetails(database.GetDB(), alerts)
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	jsonObj(c, gin.H{"alerts": alerts, "deliveryDetails": delivery, "names": names, "wallets": wallets, "droppedArchives": logger.DroppedRequestArchives(), "unreadCount": unreadCount, "archiveCount": archiveCount, "criticalUnread": criticalUnread, "page": page, "pageSize": pageSize}, nil)
}

func (a *SalesController) seen(c *gin.Context) {
	var form struct {
		Key string `json:"key"`
		All bool `json:"all"`
	}
	if !bindSales(c, &form) { return }
	if form.All == (strings.TrimSpace(form.Key) != "") {
		jsonMsg(c, "", errors.New("specify one alert key or all"))
		return
	}
	query := database.GetDB().Model(&model.PanelAlert{}).Where("(seen = ? OR seen IS NULL)", false)
	if !form.All { query = query.Where("key = ?", form.Key) }
	jsonMsg(c, "", query.Update("seen", true).Error)
}

func (a *SalesController) events(c *gin.Context) {
	tx := database.GetDB().Order("id DESC").Limit(200)
	for _, field := range []string{"actor_id", "user_id", "account_id"} {
		if id, err := strconv.Atoi(c.Query(field)); err == nil && id > 0 {
			tx = tx.Where(field+" = ?", id)
		}
	}
	if action := c.Query("action"); action != "" {
		tx = tx.Where("action = ?", action)
	}
	if unit := c.Query("unit"); unit != "" {
		tx = tx.Where("unit = ?", unit)
	}
	if since, err := strconv.ParseInt(c.Query("since"), 10, 64); err == nil {
		tx = tx.Where("at >= ?", since)
	}
	var events []model.PanelEvent
	err := tx.Find(&events).Error
	jsonObj(c, events, err)
}

func (a *SalesController) requests(c *gin.Context) {
	actor, _ := strconv.Atoi(c.Query("actor_id"))
	status, _ := strconv.Atoi(c.Query("http"))
	since, _ := strconv.ParseInt(c.Query("since"), 10, 64)
	events, err := logger.RequestEvents(func(event logger.RequestEvent) bool {
		return (actor == 0 || event.Actor == actor) && (status == 0 || event.HTTP == status) &&
			event.At.UnixMilli() >= since && strings.Contains(event.Route, c.Query("route")) &&
			(c.Query("ip") == "" || event.IP == c.Query("ip"))
	})
	jsonObj(c, events, err)
}

func (a *InboundController) processSales(radius *service.RadiusService) {
	if !salesRuntimeMu.TryLock() {
		return
	}
	defer salesRuntimeMu.Unlock()
	a.l2tpService.SetRadius(radius, "")
	a.pptpService.SetRadius(radius, "")
	a.openvpnService.SetRadius(radius, "")
	a.ocservService.SetRadius(radius, "")
	a.sstpService.SetRadius(radius, "")
	a.ikev2Service.SetRadius(radius, "")

	var sales service.SalesService
	pending, err := sales.PendingSales()
	if err != nil {
		logger.Warning("loading pending services:", err)
		return
	}
	for _, sale := range pending {
		var failure error
		if len(sale.Inbounds) == 0 {
			failure = errors.New("prepared service has no inbounds")
		}
		for _, id := range sale.Inbounds {
			inbound, err := a.inboundService.GetInbound(id)
			if err != nil || !inbound.Enable {
				failure = errors.New("a prepared service inbound is unavailable")
				break
			}
		}
		if failure == nil {
			if err := sales.ActivateSale(sale.AccountId); err != nil {
				logger.Warning("activating a prepared sale:", err)
				continue
			}
			failure = a.reconcileForInbounds(sale.Inbounds, true)
		}
		if failure == nil {
			failure = a.xrayService.RestartXray(false)
		}
		changes, err := sales.CompleteSale(sale.AccountId, failure == nil)
		if err != nil {
			logger.Warning("committing a prepared sale:", err)
		}
		if failure != nil {
			logger.Warning("provisioning a service:", failure)
		}
		if len(changes) > 0 {
			_ = a.reconcileForInbounds(changes, true)
		}
	}
}

func (a *SalesController) recoveryStatus(c *gin.Context) {
	settings, err := service.LegacyRecoverySettings()
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	bundles, err := service.LegacyRecoveryBundles()
	jsonObj(c, gin.H{"settings": settings, "bundles": bundles, "telegram": service.LegacyRecoveryBotConfigured()}, err)
}

func (a *SalesController) recoverySettings(c *gin.Context) {
	var form service.LegacyRecoveryPreferences
	if bindSales(c, &form) {
		jsonMsg(c, "", service.SaveLegacyRecoverySettings(form))
	}
}

func (a *SalesController) recoveryRun(c *gin.Context) {
	var form struct {
		Create bool `json:"create"`
	}
	if bindSales(c, &form) {
		go service.RunLegacyRecovery(form.Create)
		jsonMsg(c, "", nil)
	}
}

func (a *SalesController) recoveryDownload(c *gin.Context) {
	id := c.Param("id")
	path, err := service.LegacyRecoveryDownload(id)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.FileAttachment(path, id+".age")
}

func (a *SalesController) config(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	data, err := a.sales.ConfigArchive(session.GetLoginUser(c), id, browserHost(c))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Disposition", "attachment; filename=configuration.zip")
	c.Data(http.StatusOK, "application/zip", data)
}

func (a *SalesController) codes(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	files, err := a.sales.ConfigFiles(session.GetLoginUser(c), id, browserHost(c))
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	var codes []string
	var sources []string
	for _, file := range files {
		if file.Name == "connection-links.txt" {
			sources = append(sources, strings.Split(file.Content, "\n")...)
		}
		if strings.HasSuffix(file.Name, ".conf") && strings.HasPrefix(file.Content, "[Interface]") {
			sources = append(sources, file.Content)
		}
	}
	for _, source := range sources {
		if source == "" || len(codes) >= 32 {
			continue
		}
		if png, err := qrcode.Encode(source, qrcode.Medium, 256); err == nil {
			codes = append(codes, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png))
		}
	}
	c.Header("Cache-Control", "no-store")
	jsonObj(c, codes, nil)
}
