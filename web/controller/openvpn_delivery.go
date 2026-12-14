package controller

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/service"
)

// The parent group is super-admin only. There is deliberately no read-token,
// update-token, copy-token or test-send endpoint.
func registerDeliveryRoutes(root *gin.RouterGroup) {
	root.GET("/delivery", deliveryList)
	root.POST("/delivery/bots/add", deliveryAddBot)
	root.POST("/delivery/bots/delete", deliveryDeleteBot)
	root.POST("/delivery/bindings/save", deliverySaveBinding)
	root.POST("/delivery/bindings/delete", deliveryDeleteBinding)
	root.POST("/delivery/bindings/toggle", deliveryToggleBinding)
	root.POST("/delivery/jobs/retry", deliveryRetryJob)
}

func deliveryList(c *gin.Context) {
	db := database.GetDB()
	var bots []model.DeliveryBot
	var bindings []model.DeliveryBinding
	var jobs []model.DeliveryJob
	var counts []struct { State string `json:"state"`; Count int64 `json:"count"` }
	var actors []struct { ID int `json:"id"`; Username string `json:"username"` }
	var inboundRows []model.Inbound
	var inbounds []struct { ID int `json:"id"`; Remark string `json:"remark"`; UDPEnabled bool `json:"udpEnabled"`; Enabled bool `json:"enabled"` }
	if db.Select("id","username","description").Order("id").Find(&bots).Error != nil ||
		db.Order("id").Find(&bindings).Error != nil ||
		db.Where("state IN ?",[]string{"failed","unknown","canceled"}).Order("updated_at DESC").Limit(10).Find(&jobs).Error != nil ||
		db.Model(&model.DeliveryJob{}).Select("state, count(*) as count").Where("state <> ?","archived").Group("state").Scan(&counts).Error != nil ||
		db.Model(&model.User{}).Select("id","username").Where("enable = ?",true).Scan(&actors).Error != nil ||
		db.Select("id","remark","protocol","enable").Where("protocol = ?",model.OPENVPN).Find(&inboundRows).Error != nil {
		pureJsonMsg(c,http.StatusInternalServerError,false,"Delivery settings unavailable"); return
	}
	ovpn:=&service.OpenVpnService{}
	for _,in:=range inboundRows {
		inbounds=append(inbounds,struct { ID int `json:"id"`; Remark string `json:"remark"`; UDPEnabled bool `json:"udpEnabled"`; Enabled bool `json:"enabled"` }{in.Id,in.Remark,ovpn.PanelOpenVPNUDPEnabled(&in),in.Enable})
	}
	c.Header("Cache-Control","private, no-store")
	type deliveryLogRow struct { model.DeliveryJob; Retryable bool `json:"retryable"` }
	logRows:=make([]deliveryLogRow,0,len(jobs))
	for _,j:=range jobs {
		retryable:=false
		if j.State=="failed" && j.MessageID==0 && j.SecondMessageID==0 {
			for _,b:=range bindings { if !b.Disabled && b.ActorID==j.ActorID && b.InboundID==j.InboundID && b.BotID==j.BotID && b.Revision==j.BindingRevision && (b.Domain=="" || b.Domain==j.RequestHost) { retryable=true;break } }
		}
		logRows=append(logRows,deliveryLogRow{j,retryable})
	}
	jsonObj(c,gin.H{"bots":bots,"bindings":bindings,"jobs":logRows,"counts":counts,"actors":actors,"inbounds":inbounds},nil)
}

func deliveryAddBot(c *gin.Context) {
	c.Header("Cache-Control","private, no-store")
	var f struct { Token string `json:"token"`; Description string `json:"description"` }
	if !bindSales(c,&f) { return }
	err := service.AddDeliveryBot(c.Request.Context(),f.Token,f.Description)
	f.Token = ""
	jsonMsg(c,"",err)
}

func deliveryDeleteBot(c *gin.Context) {
	var f struct { ID int64 `json:"id"` }
	if !bindSales(c,&f) { return }
	if f.ID <= 0 { jsonMsg(c,"",errors.New("invalid bot")); return }
	if service.DeleteDeliveryBot(f.ID) != nil { jsonMsg(c,"",errors.New("bot deletion failed")); return }
	jsonMsg(c,"",nil)
}

func deliverySaveBinding(c *gin.Context) {
	var f model.DeliveryBinding
	if !bindSales(c,&f) { return }
	if f.Domain=="" { jsonMsg(c,"",errors.New("Enter the request domain")); return }
	if err := service.SetDeliveryBinding(f); err != nil { jsonMsg(c,"",errors.New("Invalid or duplicate domain, unavailable operator, inbound or transport. Give any legacy assignment a domain first.")); return }
	jsonMsg(c,"",nil)
}

func deliveryDeleteBinding(c *gin.Context) {
	var f struct { ID int `json:"id"` }
	if !bindSales(c,&f) { return }
	if f.ID <= 0 || service.DeleteDeliveryBinding(f.ID) != nil { jsonMsg(c,"",errors.New("assignment deletion failed")); return }
	jsonMsg(c,"",nil)
}

func deliveryToggleBinding(c *gin.Context) {
	var f struct { ID int `json:"id"`; Enabled *bool `json:"enabled"` }
	if !bindSales(c,&f) { return }
	if f.ID<=0 || f.Enabled==nil { jsonMsg(c,"",errors.New("invalid delivery state"));return }
	if err:=service.ToggleDeliveryBinding(f.ID,*f.Enabled);err!=nil { jsonMsg(c,"",errors.New("Cannot change delivery state; check bot, inbound, permissions and UDP settings"));return }
	jsonMsg(c,"",nil)
}

func deliveryRetryJob(c *gin.Context) {
	var f struct { ID string `json:"id"` }
	if !bindSales(c,&f) { return }
	if err:=service.RetryOpenVPNDelivery(f.ID);err!=nil { jsonMsg(c,"",errors.New("Retry unavailable: original assignment changed, disabled, or result is uncertain"));return }
	jsonMsg(c,"",nil)
}
