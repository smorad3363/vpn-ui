package sub

import (
	"strings"

	"github.com/goccy/go-json"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/service"
)

type manualConnection struct {
	Protocol string
	Remark   string
	Host     string
	Port     int
	Username string
	Password string
	PSK      string
}

// These protocols take manual setup values and have no share URI.
func (s *SubService) manualConnection(inbound *model.Inbound, client model.Client) (manualConnection, bool) {
	var protocol, psk string
	switch inbound.Protocol {
	case model.L2TP:
		protocol = "L2TP"
		var settings struct {
			IPsecEnable bool   `json:"ipsecEnable"`
			IPsecPSK    string `json:"ipsecPsk"`
		}
		_ = json.Unmarshal([]byte(inbound.Settings), &settings)
		if settings.IPsecEnable {
			protocol = "L2TP/IPsec"
			psk = settings.IPsecPSK
		}
	case model.IKEV2:
		protocol = "IKEv2"
		var settings struct {
			AuthMode string `json:"authMode"`
			PSK      string `json:"psk"`
		}
		_ = json.Unmarshal([]byte(inbound.Settings), &settings)
		if settings.AuthMode == "psk" {
			psk = settings.PSK
		}
	case model.PPTP:
		protocol = "PPTP"
	case model.OPENCONNECT:
		protocol = "OpenConnect"
	case model.SSTP:
		protocol = "SSTP"
	default:
		return manualConnection{}, false
	}

	host := strings.TrimSpace(inbound.Listen)
	switch host {
	case "", "0.0.0.0", "::", "::0":
		host = s.address
	}
	if strings.TrimSpace(psk) == "" {
		psk = ""
	}
	return manualConnection{
		Protocol: protocol,
		Remark:   inbound.Remark,
		Host:     service.SalesEndpoint(inbound.Id, client.Email, host),
		Port:     inbound.Port,
		Username: client.Email,
		Password: client.Password,
		PSK:      psk,
	}, true
}
