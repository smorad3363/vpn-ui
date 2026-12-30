package sub

import (
	"net"
	"net/url"
	"strconv"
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
	username := client.Email
	var protocol, psk string
	switch inbound.Protocol {
	case model.L2TP:
		// The inbound ID field holds the VPN login. Email identifies the account.
		if strings.TrimSpace(client.ID) != "" {
			username = client.ID
		} else if strings.TrimSpace(client.VpnUsername) != "" {
			username = client.VpnUsername
		}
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
	port := inbound.Port
	// A manual L2TP card must advertise the configured connection endpoint,
	// not the subscription request host (which may be a separate web server).
	if inbound.Protocol == model.L2TP {
		var settings struct {
			ExternalProxy []model.ClientExternalProxy `json:"externalProxy"`
		}
		if json.Unmarshal([]byte(inbound.Settings), &settings) == nil {
			for _, endpoint := range settings.ExternalProxy {
				if dest := strings.TrimSpace(endpoint.Dest); dest != "" {
					host = dest
					if endpoint.Port > 0 && endpoint.Port <= 65535 {
						port = endpoint.Port
					}
					break
				}
			}
		}
	}
	if strings.TrimSpace(psk) == "" {
		psk = ""
	}
	return manualConnection{
		Protocol: protocol,
		Remark:   inbound.Remark,
		Host:     service.SalesEndpoint(inbound.Id, client.Email, host),
		Port:     port,
		Username: username,
		Password: client.Password,
		PSK:      psk,
	}, true
}

// l2tpCard follows the upstream display convention for text consumers.
// It is a credential card, never a native Trojan outbound.
func (c manualConnection) l2tpCard() string {
	if c.Host == "" || c.Port <= 0 || c.Username == "" || c.Password == "" {
		return ""
	}
	label := c.Protocol + " user=" + c.Username + " pass=" + c.Password
	if c.PSK != "" {
		label += " psk=" + c.PSK
	}
	u := url.URL{
		Scheme:   "trojan",
		User:     url.User(c.Password),
		Host:     net.JoinHostPort(strings.Trim(c.Host, "[]"), strconv.Itoa(c.Port)),
		Fragment: label,
	}
	return u.String()
}
