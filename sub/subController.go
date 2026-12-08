package sub

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v2/config"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/service"

	"github.com/gin-gonic/gin"
)

// SUBController handles HTTP requests for subscription links and JSON configurations.
type SUBController struct {
	subTitle         string
	subSupportUrl    string
	subProfileUrl    string
	subAnnounce      string
	subEnableRouting bool
	subRoutingRules  string
	subGuideEnable   bool
	subGuideText     string
	subPath          string
	subJsonPath      string
	subClashPath     string
	jsonEnabled      bool
	clashEnabled     bool
	subEncrypt       bool
	updateInterval   string
	renewalEnable    bool
	renewalPayment   string
	renewalPlans     []service.TelegramRenewalPlan

	subService      *SubService
	subJsonService  *SubJsonService
	subClashService *SubClashService
}

// NewSUBController creates a new subscription controller with the given configuration.
func NewSUBController(
	g *gin.RouterGroup,
	subPath string,
	jsonPath string,
	clashPath string,
	jsonEnabled bool,
	clashEnabled bool,
	encrypt bool,
	showInfo bool,
	rModel string,
	update string,
	jsonFragment string,
	jsonNoise string,
	jsonMux string,
	jsonRules string,
	subTitle string,
	subSupportUrl string,
	subProfileUrl string,
	subAnnounce string,
	subEnableRouting bool,
	subRoutingRules string,
	subGuideEnable bool,
	subGuideText string,
	renewalEnable bool,
	renewalPayment string,
	renewalPlans []service.TelegramRenewalPlan,
) *SUBController {
	sub := NewSubService(showInfo, rModel)
	a := &SUBController{
		subTitle:         subTitle,
		subSupportUrl:    subSupportUrl,
		subProfileUrl:    subProfileUrl,
		subAnnounce:      subAnnounce,
		subEnableRouting: subEnableRouting,
		subRoutingRules:  subRoutingRules,
		subGuideEnable:   subGuideEnable,
		subGuideText:     subGuideText,
		subPath:          subPath,
		subJsonPath:      jsonPath,
		subClashPath:     clashPath,
		jsonEnabled:      jsonEnabled,
		clashEnabled:     clashEnabled,
		subEncrypt:       encrypt,
		updateInterval:   update,
		renewalEnable:    renewalEnable,
		renewalPayment:   renewalPayment,
		renewalPlans:     renewalPlans,

		subService:      sub,
		subJsonService:  NewSubJsonService(jsonFragment, jsonNoise, jsonMux, jsonRules, sub),
		subClashService: NewSubClashService(sub),
	}
	a.initRouter(g)
	return a
}

// initRouter registers HTTP routes for subscription links and JSON endpoints
// on the provided router group.
func (a *SUBController) initRouter(g *gin.RouterGroup) {
	gLink := g.Group(a.subPath)
	readMethods := []string{http.MethodGet, http.MethodHead}
	gLink.Match(readMethods, ":subid", a.subs)
	gLink.GET(":subid/ssh-apps", a.sshApps)
	gLink.POST(":subid/renew", a.renew)
	// Client config downloads offered by the subscriber page (OpenVPN .ovpn, wg-c/awg
	// .conf). Under the raw sub path so it inherits the same host, port and base path,
	// and so the subId stays the only credential involved.
	gLink.Match(readMethods, ":subid/configs/:key", a.subConfig)
	if a.jsonEnabled {
		gJson := g.Group(a.subJsonPath)
		gJson.Match(readMethods, ":subid", a.subJsons)
	}
	if a.clashEnabled {
		gClash := g.Group(a.subClashPath)
		gClash.Match(readMethods, ":subid", a.subClashs)
	}
}

// subs handles HTTP requests for subscription links, returning either HTML page or base64-encoded subscription data.
func (a *SUBController) subs(c *gin.Context) {
	a.renderSubscription(c, c.Param("subid"), false)
}

var legacyOpenVPNSubID = regexp.MustCompile(`^[A-Za-z0-9_-]{16}$`)

// Some OpenVPN integrations append the generated subscription ID directly to
// the listener URL. Keep that read-only form on the subscription listener.
func (a *SUBController) legacyRootOpenVPN(c *gin.Context) {
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		return
	}
	subID := strings.TrimPrefix(c.Request.URL.Path, "/")
	if legacyOpenVPNSubID.MatchString(subID) {
		a.renderSubscription(c, subID, true)
	}
}

func (a *SUBController) renderSubscription(c *gin.Context, subId string, rootOpenVPN bool) {
	scheme, host, hostWithPort, hostHeader := a.subService.ResolveRequest(c)
	subs, lastOnline, traffic, err := a.subService.getSubs(subId, host, rootOpenVPN)
	if rootOpenVPN && err != nil {
		// Keep Gin's ordinary 404 when this ID has no enabled OpenVPN client.
		return
	}
	// The HTML subscription page contains live account quota/expiry and must never
	// be replayed from a browser or intermediary cache after a renewal. Raw
	// subscription responses get the same policy through ApplyCommonHeaders below,
	// but the HTML branch returns before that helper is called.
	c.Writer.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	c.Writer.Header().Set("Pragma", "no-cache")
	c.Writer.Header().Set("Expires", "0")

	// An empty link list is NOT an error: an account whose only inbounds are wg-c/awg
	// has real usage and a real expiry to report, but no single-line raw form (its
	// config comes from the Clash sub). Erroring here would hide the traffic/days page
	// from exactly those accounts. GetSubs already errors when the subId matches nothing.
	if err != nil {
		c.String(400, "Error!")
	} else {
		result := ""
		for _, sub := range subs {
			result += sub + "\n"
		}

		// If the request expects HTML (e.g., browser) or explicitly asked (?html=1 or ?view=html), render the info page here
		accept := c.GetHeader("Accept")
		if strings.Contains(strings.ToLower(accept), "text/html") || c.Query("html") == "1" || strings.EqualFold(c.Query("view"), "html") {
			// Build page data in service
			subURL, subJsonURL, subClashURL := a.subService.BuildURLs(scheme, hostWithPort, a.subPath, a.subJsonPath, a.subClashPath, subId)
			if !a.jsonEnabled {
				subJsonURL = ""
			}
			if !a.clashEnabled {
				subClashURL = ""
			}
			// Get base_path from context (set by middleware)
			basePath, exists := c.Get("base_path")
			if !exists {
				basePath = "/"
			}
			// Add subId to base_path for asset URLs
			basePathStr := basePath.(string)
			if basePathStr == "/" {
				basePathStr = "/" + subId + "/"
			} else {
				// Remove trailing slash if exists, add subId, then add trailing slash
				basePathStr = strings.TrimRight(basePathStr, "/") + "/" + subId + "/"
			}
			page := a.subService.BuildPageData(subId, hostHeader, traffic, lastOnline, subs, subURL, subJsonURL, subClashURL, basePathStr)
			// OpenVPN and WireGuard cannot be set up from a link: the page offers their
			// config files as downloads. Rendered only for the browser view, since a
			// subscription client has no use for them.
			page.Configs = a.subService.ConfigLinks(subId, host, scheme, hostWithPort, a.subPath)
			page.SSHApps = a.subService.SSHAppLinks(subId, host)
			c.HTML(200, "subpage.html", gin.H{
				"title":           "subscription.title",
				"cur_ver":         config.GetVersion(),
				"asset_ver":       config.GetAssetVersion(),
				"host":            page.Host,
				"base_path":       page.BasePath,
				"sId":             page.SId,
				"download":        page.Download,
				"upload":          page.Upload,
				"total":           page.Total,
				"used":            page.Used,
				"remained":        page.Remained,
				"expire":          page.Expire,
				"lastOnline":      page.LastOnline,
				"datepicker":      page.Datepicker,
				"downloadByte":    page.DownloadByte,
				"uploadByte":      page.UploadByte,
				"totalByte":       page.TotalByte,
				"subUrl":          page.SubUrl,
				"subJsonUrl":      page.SubJsonUrl,
				"subClashUrl":     page.SubClashUrl,
				"result":          page.Result,
				"configs":         page.Configs,
				"sshApps":         page.SSHApps,
				"subGuideEnable":  a.subGuideEnable,
				"subGuideText":    a.subGuideText,
				"renewalEnable":   a.renewalEnable,
				"renewalPayment":  a.renewalPayment,
				"renewalPlans":    a.renewalPlans,
				"renewalEndpoint": strings.TrimRight(a.subPath, "/") + "/" + subId + "/renew",
			})
			return
		}

		// Add headers
		header := fmt.Sprintf("upload=%d; download=%d; total=%d; expire=%d", traffic.Up, traffic.Down, traffic.Total, traffic.ExpiryTime/1000)
		profileUrl := a.subProfileUrl
		if profileUrl == "" {
			requestURI := c.Request.RequestURI
			if rootOpenVPN {
				canonical := url.URL{
					Path:     strings.TrimRight(a.subPath, "/") + "/" + subId,
					RawQuery: c.Request.URL.RawQuery,
				}
				requestURI = canonical.RequestURI()
			}
			profileUrl = fmt.Sprintf("%s://%s%s", scheme, hostWithPort, requestURI)
		}
		a.ApplyCommonHeaders(c, header, a.updateInterval, a.subTitle, a.subSupportUrl, profileUrl, a.subAnnounce, a.subEnableRouting, a.subRoutingRules)

		if a.subEncrypt {
			c.String(200, base64.StdEncoding.EncodeToString([]byte(result)))
		} else {
			c.String(200, result)
		}
	}
}

func (a *SUBController) sshApps(c *gin.Context) {
	subID := c.Param("subid")
	_, host, _, _ := a.subService.ResolveRequest(c)
	c.JSON(200, gin.H{"items": a.subService.SSHAppLinks(subID, host)})
}

// subConfig serves one client config file (an OpenVPN .ovpn or a WireGuard/AmneziaWG
// .conf) for the account behind the subId. The key names an inbound and variant; anything
// that does not resolve to a config this subscription owns is a flat 404, so the route
// says nothing about inbounds the caller has no subId for.
func (a *SUBController) subConfig(c *gin.Context) {
	subId := c.Param("subid")
	_, host, _, _ := a.subService.ResolveRequest(c)
	cfg, ok := a.subService.ConfigFile(subId, host, c.Param("key"))
	if !ok {
		c.String(404, "Not found")
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", cfg.Filename))
	c.Data(200, cfg.ContentType+"; charset=utf-8", []byte(cfg.Content))
}

// subJsons handles HTTP requests for JSON subscription configurations.
func (a *SUBController) subJsons(c *gin.Context) {
	subId := c.Param("subid")
	scheme, host, hostWithPort, _ := a.subService.ResolveRequest(c)
	jsonSub, header, err := a.subJsonService.GetJson(subId, host)
	if err != nil || len(jsonSub) == 0 {
		c.String(400, "Error!")
	} else {
		profileUrl := a.subProfileUrl
		if profileUrl == "" {
			profileUrl = fmt.Sprintf("%s://%s%s", scheme, hostWithPort, c.Request.RequestURI)
		}
		a.ApplyCommonHeaders(c, header, a.updateInterval, a.subTitle, a.subSupportUrl, profileUrl, a.subAnnounce, a.subEnableRouting, a.subRoutingRules)

		c.String(200, jsonSub)
	}
}

func (a *SUBController) subClashs(c *gin.Context) {
	subId := c.Param("subid")
	scheme, host, hostWithPort, _ := a.subService.ResolveRequest(c)
	clashSub, header, err := a.subClashService.GetClash(subId, host)
	if err != nil || len(clashSub) == 0 {
		c.String(400, "Error!")
	} else {
		profileUrl := a.subProfileUrl
		if profileUrl == "" {
			profileUrl = fmt.Sprintf("%s://%s%s", scheme, hostWithPort, c.Request.RequestURI)
		}
		a.ApplyCommonHeaders(c, header, a.updateInterval, a.subTitle, a.subSupportUrl, profileUrl, a.subAnnounce, a.subEnableRouting, a.subRoutingRules)
		c.Data(200, "application/yaml; charset=utf-8", []byte(clashSub))
	}
}

// ApplyCommonHeaders sets common HTTP headers for subscription responses including user info, update interval, and profile title.
func (a *SUBController) ApplyCommonHeaders(
	c *gin.Context,
	header,
	updateInterval,
	profileTitle string,
	profileSupportUrl string,
	profileUrl string,
	profileAnnounce string,
	profileEnableRouting bool,
	profileRoutingRules string,
) {
	// Subscription data is account state, not a static asset. After a renewal the
	// very next fetch must expose the new quota and expiry, so prevent browser/proxy
	// caches from serving the pre-renewal response.
	c.Writer.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	c.Writer.Header().Set("Pragma", "no-cache")
	c.Writer.Header().Set("Expires", "0")
	c.Writer.Header().Set("Subscription-Userinfo", header)
	c.Writer.Header().Set("Profile-Update-Interval", updateInterval)

	//Basics
	if profileTitle != "" {
		c.Writer.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(profileTitle)))
	}
	if profileSupportUrl != "" {
		c.Writer.Header().Set("Support-Url", profileSupportUrl)
	}
	if profileUrl != "" {
		c.Writer.Header().Set("Profile-Web-Page-Url", profileUrl)
	}
	if profileAnnounce != "" {
		c.Writer.Header().Set("Announce", "base64:"+base64.StdEncoding.EncodeToString([]byte(profileAnnounce)))
	}

	//Advanced (Happ)
	c.Writer.Header().Set("Routing-Enable", strconv.FormatBool(profileEnableRouting))
	if profileRoutingRules != "" {
		c.Writer.Header().Set("Routing", profileRoutingRules)
	}
}

// renew accepts a receipt from the public subscription page. The uploaded bytes are
// held in memory and handed directly to Telegram, so no receipt is persisted on disk.
func (a *SUBController) renew(c *gin.Context) {
	if !a.renewalEnable {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Renewal is currently disabled."})
		return
	}
	subID := strings.TrimSpace(c.Param("subid"))
	planID := strings.TrimSpace(c.PostForm("plan"))
	if subID == "" || planID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Subscription and plan are required."})
		return
	}
	allowed := false
	for _, p := range a.renewalPlans {
		if p.ID == planID {
			allowed = true
			break
		}
	}
	if !allowed {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Selected renewal plan is unavailable."})
		return
	}
	var account model.Account
	if err := database.GetDB().Where("sub_id = ?", subID).First(&account).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Subscription account not found."})
		return
	}
	var pending model.TelegramRenewalRequest
	if err := database.GetDB().Where("email = ? AND status = ?", account.Email, "pending").First(&pending).Error; err == nil {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "A renewal request is already waiting for admin review."})
		return
	}
	file, header, err := c.Request.FormFile("receipt")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Please upload the payment receipt."})
		return
	}
	defer file.Close()
	const maxReceipt = 10 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxReceipt+1))
	if err != nil || len(data) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Could not read the receipt."})
		return
	}
	if len(data) > maxReceipt {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "message": "Receipt must be 10 MB or smaller."})
		return
	}
	receiptType := "document"
	if strings.HasPrefix(strings.ToLower(header.Header.Get("Content-Type")), "image/") {
		receiptType = "photo"
	}
	if err := service.SubmitWebRenewalRequest(account.Email, planID, receiptType, header.Filename, data); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Receipt sent to the administrator for review."})
}
