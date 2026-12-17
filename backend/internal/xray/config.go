package xray

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/atlasvpn/backend/internal/models"
	"golang.org/x/crypto/curve25519"
)

const BackbonePort = 2087

// DeriveBackbonePassword derives a strong deterministic Trojan password from a node's BridgeUUID.
func DeriveBackbonePassword(bridgeSecret string) string {
	sum := sha256.Sum256([]byte("atlasvpn-trojan-backbone-v1:" + bridgeSecret))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

type RealityKeyPair struct {
	PrivateKey string `json:"private_key"`
	PublicKey  string `json:"public_key"`
	ShortID    string `json:"short_id"`
}

// GenerateRealityKeys generates an x25519 keypair in Xray's exact RawURLEncoding format + random shortId.
func GenerateRealityKeys() (*RealityKeyPair, error) {
	var priv [32]byte
	if _, err := rand.Read(priv[:]); err != nil {
		return nil, err
	}
	// Clamp private key per Curve25519 spec (same as xray x25519)
	priv[0] &= 248
	priv[31] &= 127
	priv[31] |= 64

	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		return nil, err
	}

	shortBytes := make([]byte, 8)
	if _, err := rand.Read(shortBytes); err != nil {
		return nil, err
	}

	return &RealityKeyPair{
		PrivateKey: base64.RawURLEncoding.EncodeToString(priv[:]),
		PublicKey:  base64.RawURLEncoding.EncodeToString(pub),
		ShortID:    hex.EncodeToString(shortBytes),
	}, nil
}

type XrayClient struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Flow  string `json:"flow,omitempty"`
}

// RouteTarget pairs an active multi-route entry on an Iran Edge node with its target Foreign Exit node.
type RouteTarget struct {
	Route   models.NodeRoute
	Foreign *models.Node
}

func buildVlessRealityInbound(tag string, port int, clients []XrayClient, rc models.RealityConfig) map[string]any {
	return map[string]any{
		"tag":      tag,
		"listen":   "0.0.0.0",
		"port":     port,
		"protocol": "vless",
		"settings": map[string]any{
			"clients":    clients,
			"decryption": "none",
		},
		"streamSettings": map[string]any{
			"network":  "tcp",
			"security": "reality",
			"realitySettings": map[string]any{
				"show":        false,
				"dest":        rc.Dest,
				"xver":        0,
				"serverNames": []string{rc.SNI},
				"privateKey":  rc.PrivateKey,
				"shortIds":    []string{rc.ShortID, ""},
			},
		},
		"sniffing": map[string]any{
			"enabled":      true,
			"destOverride": []string{"http", "tls", "quic"},
		},
	}
}

func buildForeignOutbound(tag string, upstream *models.Node) map[string]any {
	upRC := upstream.ParseRealityConfig()
	bridgeSecret := upRC.BridgeUUID
	if bridgeSecret == "" {
		bridgeSecret = upstream.ID.String()
	}
	upAddr := upstream.PublicIP
	if upstream.Domain != "" {
		upAddr = upstream.Domain
	}

	if upRC.CFWorkerHost != "" {
		wsPath := upRC.CFWorkerPath
		if wsPath == "" {
			wsPath = "/atlas-bridge-9f3a7c2e"
		}
		return map[string]any{
			"tag":      tag,
			"protocol": "vless",
			"settings": map[string]any{
				"vnext": []map[string]any{
					{
						"address": upRC.CFWorkerHost,
						"port":    443,
						"users": []map[string]any{
							{
								"id":         bridgeSecret,
								"encryption": "none",
							},
						},
					},
				},
			},
			"streamSettings": map[string]any{
				"network":  "ws",
				"security": "tls",
				"tlsSettings": map[string]any{
					"serverName": upRC.CFWorkerHost,
					"alpn":       []string{"http/1.1"},
				},
				"wsSettings": map[string]any{
					"path": wsPath,
					"host": upRC.CFWorkerHost,
				},
				"sockopt": map[string]any{
					"tcpNoDelay":       true,
					"tcpKeepAliveIdle": 60,
				},
			},
		}
	}

	// Direct Trojan/TCP + CA-verified TLS 1.3 (NO Mux) to Foreign Exit.
	return map[string]any{
		"tag":      tag,
		"protocol": "trojan",
		"settings": map[string]any{
			"servers": []map[string]any{
				{
					"address":  upAddr,
					"port":     BackbonePort,
					"password": DeriveBackbonePassword(bridgeSecret),
				},
			},
		},
		"streamSettings": map[string]any{
			"network":  "tcp",
			"security": "tls",
			"tlsSettings": map[string]any{
				"serverName": upstream.PublicIP,
				"certificates": []map[string]any{
					{
						"usage":           "verify",
						"certificateFile": "/etc/atlasvpn/certs/ca.crt",
					},
				},
			},
			"sockopt": map[string]any{
				"tcpNoDelay":       true,
				"tcpKeepAliveIdle": 60,
			},
		},
	}
}

// BuildNodeConfig generates a full Xray-core JSON config for either an Iran Edge Relay node or a Foreign Exit node.
func BuildNodeConfig(node *models.Node, upstream *models.Node, activeSubs []models.Subscription, routes ...RouteTarget) ([]byte, error) {
	rc := node.ParseRealityConfig()

	var clients []XrayClient
	if node.Role == "iran_edge" {
		for _, sub := range activeSubs {
			clients = append(clients, XrayClient{
				ID:    sub.XrayUUID.String(),
				Email: sub.ID.String(),
				Flow:  rc.Flow,
			})
		}
	} else {
		// Foreign exit accepts the bridge UUID (from Iran edge nodes) AND also active subscription UUIDs
		// (so direct testing or future direct-exit plans work seamlessly).
		if rc.BridgeUUID != "" {
			clients = append(clients, XrayClient{
				ID:    rc.BridgeUUID,
				Email: "bridge@" + node.ID.String(),
				// Empty flow on bridge client so Iran Edge can use persistent Mux without double-Vision stalls
				Flow: "",
			})
		}
		for _, sub := range activeSubs {
			clients = append(clients, XrayClient{
				ID:    sub.XrayUUID.String(),
				Email: sub.ID.String(),
				Flow:  rc.Flow,
			})
		}
	}

	if clients == nil {
		clients = []XrayClient{}
	}

	inbounds := []map[string]any{
		{
			"tag":      "api",
			"listen":   "127.0.0.1",
			"port":     10085,
			"protocol": "dokodemo-door",
			"settings": map[string]any{
				"address": "127.0.0.1",
			},
		},
	}

	useMultiRoutes := node.Role == "iran_edge" && len(routes) > 0
	if useMultiRoutes {
		for i, rt := range routes {
			tag := "vless-in"
			if i > 0 {
				tag = fmt.Sprintf("vless-in-%d", rt.Route.ListenPort)
			}
			inbounds = append(inbounds, buildVlessRealityInbound(tag, rt.Route.ListenPort, clients, rc))
		}
	} else {
		inbounds = append(inbounds, buildVlessRealityInbound("vless-in", node.XrayPort, clients, rc))
	}

	if node.Role == "foreign_exit" {
		bridgeUUID := rc.BridgeUUID
		if bridgeUUID == "" {
			bridgeUUID = node.ID.String()
		}
		if rc.CFWorkerHost != "" {
			// Cloudflare Worker unwraps TLS+WS and forwards raw TCP bytes to port 2087.
			// Inner VMess (AES-128-GCM) keeps traffic 100% End-to-End encrypted from Iran Xray to France Xray.
			inbounds = append(inbounds, map[string]any{
				"tag":      "backbone-in",
				"listen":   "0.0.0.0",
				"port":     BackbonePort,
				"protocol": "vmess",
				"settings": map[string]any{
					"clients": []map[string]any{
						{"id": bridgeUUID},
					},
				},
				"streamSettings": map[string]any{
					"network": "tcp",
					"sockopt": map[string]any{
						"tcpNoDelay":       true,
						"tcpKeepAliveIdle": 60,
					},
				},
			})
		} else {
			// Direct Trojan/TCP + CA-verified TLS 1.3 backbone inbound (for clean direct links).
			inbounds = append(inbounds, map[string]any{
				"tag":      "backbone-in",
				"listen":   "0.0.0.0",
				"port":     BackbonePort,
				"protocol": "trojan",
				"settings": map[string]any{
					"clients": []map[string]any{
						{"password": DeriveBackbonePassword(bridgeUUID)},
					},
				},
				"streamSettings": map[string]any{
					"network":  "tcp",
					"security": "tls",
					"tlsSettings": map[string]any{
						"certificates": []map[string]any{
							{
								"certificateFile": "/etc/atlasvpn/certs/node.crt",
								"keyFile":         "/etc/atlasvpn/certs/node.key",
							},
						},
					},
					"sockopt": map[string]any{
						"tcpNoDelay":       true,
						"tcpKeepAliveIdle": 60,
					},
				},
			})
		}
	}

	var outbounds []map[string]any
	var routingRules []map[string]any

	routingRules = append(routingRules, map[string]any{
		"type":        "field",
		"inboundTag":  []string{"api"},
		"outboundTag": "api",
	})

	// Collect VIP subscriptions with per-user Iran Direct routing enabled
	var iranDirectUsers []string
	if node.Role == "iran_edge" {
		for _, sub := range activeSubs {
			if sub.IranDirect {
				iranDirectUsers = append(iranDirectUsers, sub.ID.String())
			}
		}
	}

	buildIranDirectRules := func() []map[string]any {
		if len(iranDirectUsers) == 0 {
			return nil
		}
		return []map[string]any{
			{
				"type":        "field",
				"user":        iranDirectUsers,
				"domain":      []string{"regexp:.*\\.ir$", "geosite:category-ir"},
				"outboundTag": "direct",
			},
			{
				"type":        "field",
				"user":        iranDirectUsers,
				"ip":          []string{"geoip:ir"},
				"outboundTag": "direct",
			},
		}
	}

	if useMultiRoutes {
		addedOutbounds := map[string]bool{}
		for i, rt := range routes {
			if rt.Foreign == nil {
				continue
			}
			outTag := "exit-" + rt.Foreign.ID.String()
			if !addedOutbounds[outTag] {
				outbounds = append(outbounds, buildForeignOutbound(outTag, rt.Foreign))
				addedOutbounds[outTag] = true
			}
			inTag := "vless-in"
			if i > 0 {
				inTag = fmt.Sprintf("vless-in-%d", rt.Route.ListenPort)
			}
			routingRules = append(routingRules, map[string]any{
				"type":        "field",
				"inboundTag":  []string{inTag},
				"outboundTag": outTag,
			})
		}
		outbounds = append(outbounds, map[string]any{
			"tag":      "direct",
			"protocol": "freedom",
		})
		outbounds = append(outbounds, map[string]any{
			"tag":      "blocked",
			"protocol": "blackhole",
		})
		// Insert private IP block + optional per-user Iran Direct rules right after api rule (before exit forwarding rules)
		privateBlock := map[string]any{
			"type":        "field",
			"ip":          []string{"geoip:private"},
			"outboundTag": "blocked",
		}
		prefix := []map[string]any{routingRules[0], privateBlock}
		prefix = append(prefix, buildIranDirectRules()...)
		routingRules = append(prefix, routingRules[1:]...)
	} else if node.Role == "iran_edge" && upstream != nil {
		outbounds = append(outbounds, buildForeignOutbound("foreign-exit", upstream))
		outbounds = append(outbounds, map[string]any{
			"tag":      "direct",
			"protocol": "freedom",
		})
		outbounds = append(outbounds, map[string]any{
			"tag":      "blocked",
			"protocol": "blackhole",
		})

		// Block private IP ranges for security (prevent SSRF to internal Iran network)
		routingRules = append(routingRules, map[string]any{
			"type":        "field",
			"ip":          []string{"geoip:private"},
			"outboundTag": "blocked",
		})
		routingRules = append(routingRules, buildIranDirectRules()...)
		// Forward all remaining user traffic through the Foreign Exit tunnel
		routingRules = append(routingRules, map[string]any{
			"type":        "field",
			"inboundTag":  []string{"vless-in"},
			"outboundTag": "foreign-exit",
		})
	} else {
		// Foreign exit: send traffic to open internet, block private IPs & BitTorrent abuse
		outbounds = append(outbounds, map[string]any{
			"tag":      "direct",
			"protocol": "freedom",
			"settings": map[string]any{
				"domainStrategy": "UseIPv4",
			},
		})
		outbounds = append(outbounds, map[string]any{
			"tag":      "blocked",
			"protocol": "blackhole",
		})
		routingRules = append(routingRules, map[string]any{
			"type":        "field",
			"ip":          []string{"geoip:private"},
			"outboundTag": "blocked",
		})
		routingRules = append(routingRules, map[string]any{
			"type":        "field",
			"protocol":    []string{"bittorrent"},
			"outboundTag": "blocked",
		})
	}

	// CRITICAL: On Iran edge, use "AsIs" so Iran NEVER resolves DNS for filtered sites locally;
	// forward domain names straight through the encrypted tunnel to France for fast clean DNS resolution.
	routingDomainStrategy := "IPIfNonMatch"
	if node.Role == "iran_edge" {
		routingDomainStrategy = "AsIs"
	}

	cfg := map[string]any{
		"log": map[string]any{
			"loglevel": "warning",
		},
		"stats": map[string]any{},
		"api": map[string]any{
			"tag":      "api",
			"services": []string{"HandlerService", "StatsService", "RoutingService"},
		},
		"policy": map[string]any{
			"levels": map[string]any{
				"0": map[string]any{
					"statsUserUplink":   true,
					"statsUserDownlink": true,
					"statsUserOnline":   true,
				},
			},
			"system": map[string]any{
				"statsInboundUplink":    true,
				"statsInboundDownlink":  true,
				"statsOutboundUplink":   true,
				"statsOutboundDownlink": true,
			},
		},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"routing": map[string]any{
			"domainStrategy": routingDomainStrategy,
			"rules":          routingRules,
		},
	}

	return json.MarshalIndent(cfg, "", "  ")
}

// RegionToFlag converts a 2-letter ISO country/region code (e.g. "DE", "FR", "EU-Test") into a flag emoji (e.g. "🇩🇪", "🇫🇷", "🇪🇺").
func RegionToFlag(region string) string {
	code := ""
	for _, r := range region {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			if r >= 'a' && r <= 'z' {
				r = r - 'a' + 'A'
			}
			code += string(r)
			if len(code) == 2 {
				break
			}
		} else if len(code) > 0 {
			break
		}
	}
	if len(code) != 2 {
		return "🌍"
	}
	if code == "UK" {
		code = "GB"
	}
	return string([]rune{
		rune(0x1F1E6) + rune(code[0]-'A'),
		rune(0x1F1E6) + rune(code[1]-'A'),
	})
}

// BuildVlessRealityURI generates a standard vless:// URI fully compatible with v2rayTun, v2rayNG, Hiddify, Shadowrocket.
func BuildVlessRealityURI(node *models.Node, sub *models.Subscription) string {
	remark := fmt.Sprintf("🌊 Atlas - %s", RegionToFlag(node.Region))
	return BuildVlessRealityURIWithPortAndRemark(node, sub, node.XrayPort, remark)
}

// BuildVlessRealityURIWithPortAndRemark builds a vless:// URI for a specific listen port & custom display name (Multi-Route).
func BuildVlessRealityURIWithPortAndRemark(node *models.Node, sub *models.Subscription, port int, remark string) string {
	rc := node.ParseRealityConfig()
	host := node.PublicIP
	if node.Domain != "" {
		host = node.Domain
	}

	params := url.Values{}
	params.Set("encryption", "none")
	params.Set("security", "reality")
	params.Set("type", "tcp")
	params.Set("sni", rc.SNI)
	params.Set("fp", rc.Fingerprint)
	params.Set("pbk", rc.PublicKey)
	params.Set("sid", rc.ShortID)
	if rc.Flow != "" {
		params.Set("flow", rc.Flow)
	}

	return fmt.Sprintf("vless://%s@%s:%d?%s#%s",
		sub.XrayUUID.String(),
		host,
		port,
		params.Encode(),
		url.PathEscape(remark),
	)
}
