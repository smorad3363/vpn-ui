package controller

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func registerPanelOpenVPNUDPRoutes(g *gin.RouterGroup) {
	a := &InboundController{}
	g.GET("/openvpn/:id/udp", requirePerm(model.PermAccessInbounds), requireInboundAccess(), a.downloadPanelOpenVPNUDP)
	g.GET("/openvpn/:id/udp/status", requireSuperAdmin(), a.panelOpenVPNUDPStatus)
	g.POST("/openvpn/:id/udp/status", requireSuperAdmin(), a.setPanelOpenVPNUDP)
}

func (a *InboundController) panelOpenVPNUDPInbound(c *gin.Context) (*model.Inbound, error) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		return nil, fmt.Errorf("OpenVPN inbound not found")
	}
	inbound, err := a.inboundService.GetInbound(id)
	if err != nil || inbound == nil || inbound.Protocol != model.OPENVPN {
		return nil, fmt.Errorf("OpenVPN inbound not found")
	}
	return inbound, nil
}

func (a *InboundController) panelOpenVPNUDPStatus(c *gin.Context) {
	inbound, err := a.panelOpenVPNUDPInbound(c)
	if err != nil {
		jsonMsg(c, "OpenVPN inbound not found", err)
		return
	}
	jsonObj(c, gin.H{"enabled": a.openvpnService.PanelOpenVPNUDPEnabled(inbound)}, nil)
}

func (a *InboundController) setPanelOpenVPNUDP(c *gin.Context) {
	inbound, err := a.panelOpenVPNUDPInbound(c)
	if err != nil {
		jsonMsg(c, "OpenVPN inbound not found", err)
		return
	}
	value := c.PostForm("enable")
	if value != "true" && value != "false" {
		jsonMsg(c, "Invalid UDP state", fmt.Errorf("enable must be true or false"))
		return
	}
	err = a.openvpnService.SetPanelOpenVPNUDP(inbound, value == "true")
	a.xrayService.SetToNeedRestart()
	jsonMsg(c, "Panel UDP state updated", err)
}

func (a *InboundController) downloadPanelOpenVPNUDP(c *gin.Context) {
	inbound, err := a.panelOpenVPNUDPInbound(c)
	if err != nil || !a.filterInboundForCaller(c, inbound) {
		c.Status(http.StatusNotFound)
		return
	}
	email := strings.TrimSpace(c.Query("email"))
	if email != "" {
		clients, err := a.inboundService.GetClients(inbound)
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		found := false
		for _, client := range clients {
			if strings.EqualFold(client.Email, email) {
				found = true
				break
			}
		}
		if !found {
			c.Status(http.StatusNotFound)
			return
		}
	}
	content, err := a.openvpnService.GeneratePanelUDPClientConfig(inbound, browserHost(c), email)
	if err != nil {
		jsonMsg(c, "Failed to generate panel UDP profile", err)
		return
	}
	c.Header("Content-Disposition", "attachment; filename=client-udp.ovpn")
	c.Header("Cache-Control", "private, no-store")
	c.Data(200, "application/x-openvpn-profile", []byte(content))
}
