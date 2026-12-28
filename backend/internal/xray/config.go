package xray

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/atlasvpn/backend/internal/models"
	"golang.org/x/crypto/curve25519"
)

const (
	BackbonePort    = 2087
	BridgeCertFile  = "/etc/atlasvpn/certs/bridge/bridge.crt"
	BridgeKeyFile   = "/etc/atlasvpn/certs/bridge/bridge.key"
	CACertFile      = "/etc/atlasvpn/certs/ca/ca.crt"
	DefaultListenIP = "0.0.0.0"
)

// ReservedSystemPorts cannot be used for VLESS client listeners to avoid collisions (P0-02/03).
var ReservedSystemPorts = map[int]string{
	22:    "SSH",
	80:    "ACME HTTP-01",
	2087:  "Trojan/TLS Backbone",
	2096:  "Public Subscription HTTPS Proxy",
	5432:  "PostgreSQL",
	6379:  "Redis",
	8080:  "Control Plane / Admin Panel",
	8443:  "Node Agent mTLS",
	8444:  "France Origin mTLS",
	10085: "Xray Local API",
}

// ValidateListenerPort rejects invalid or reserved system ports.
func ValidateListenerPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("port %d out of valid range 1..65535", port)
	}
	if owner, reserved := ReservedSystemPorts[port]; reserved {
		return fmt.Errorf("port %d is reserved for %s", port, owner)
	}
	return nil
}

// DeriveBackbonePassword derives a strong deterministic Trojan password from a dedicated bridge secret.
func DeriveBackbonePassword(bridgeSecret string) string {
	sum := sha256.Sum256([]byte("atlasvpn-trojan-backbone-v1:" + bridgeSecret))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

type RealityKeyPair struct {
	PrivateKey string `json:"private_key"`
	PublicKey  string `json:"public_key"`
	ShortID    string `json:"short_id"`
}

// GenerateRealityKeys generates an x25519 keypair in Xray's exact RawURLEncoding format + random non-empty shortId.
func GenerateRealityKeys() (*RealityKeyPair, error) {
	var priv [32]byte
	if _, err := rand.Read(priv[:]); err != nil {
		return nil, err
	}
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

// ValidateRealityConfig validates keypair consistency, non-empty hex shortId, SNI/dest, and rejects CFWorkerHost (P0-01/P0-04).
func ValidateRealityConfig(rc models.RealityConfig) error {
	if strings.TrimSpace(rc.CFWorkerHost) != "" || strings.TrimSpace(rc.CFWorkerPath) != "" {
		return errors.New("cf_worker_host and cf_worker_path are quarantined and rejected")
	}
	privBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(rc.PrivateKey))
	if err != nil || len(privBytes) != 32 {
		return errors.New("invalid REALITY private_key: must be 32-byte raw-URL base64 x25519 key")
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(rc.PublicKey))
	if err != nil || len(pubBytes) != 32 {
		return errors.New("invalid REALITY public_key: must be 32-byte raw-URL base64 x25519 key")
	}
	derivedPub, err := curve25519.X25519(privBytes, curve25519.Basepoint)
	if err != nil {
		return fmt.Errorf("derive REALITY public key: %w", err)
	}
	if base64.RawURLEncoding.EncodeToString(derivedPub) != strings.TrimSpace(rc.PublicKey) {
		return errors.New("REALITY public_key does not match private_key")
	}
	sid := strings.TrimSpace(rc.ShortID)
	if sid == "" || len(sid) > 16 || len(sid)%2 != 0 {
		return errors.New("REALITY short_id must be a non-empty even-length hex string (2..16 hex chars)")
	}
	if _, err := hex.DecodeString(sid); err != nil {
		return errors.New("REALITY short_id must be valid hexadecimal")
	}
	if strings.TrimSpace(rc.SNI) == "" {
		return errors.New("REALITY sni is required")
	}
	if host, portStr, err := net.SplitHostPort(strings.TrimSpace(rc.Dest)); err != nil || host == "" || portStr == "" {
		return errors.New("REALITY dest must be host:port")
	}
	return nil
}

type XrayClient struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Flow  string `json:"flow,omitempty"`
}

// RouteTarget pairs an active multi-route entry on an Iran Edge node with its target Foreign Exit node
// and optional pooled/kernel tunnel link dial target.
type RouteTarget struct {
	Route          models.NodeRoute
	Foreign        *models.Node
	InboundTag     string             // Optional explicit canonical tag (defaults to vless-in / vless-in-<port>)
	Link           *models.TunnelLink // Non-nil when Route.LinkID is set and resolved
	TunnelDialAddr string             // Explicit validated dial host (e.g. 127.0.0.1 for pooled, tunnel IP for kernel)
	TunnelDialPort int                // Explicit validated dial port (e.g. link.LoopbackPort or 2087 for kernel)
}

// ForeignOutboundTag returns the canonical Xray outbound tag for a route target.
// Direct bridges use "exit-<exitID>" (preserving compatibility); pooled/linked routes key by exit AND link.
func ForeignOutboundTag(exitID string, linkID string) string {
	if linkID == "" {
		return "exit-" + exitID
	}
	return "exit-" + exitID + "-link-" + linkID
}

// BuildOptions allows callers to pass per-inbound authorized subscription lists (P0-04).
type BuildOptions struct {
	// PerInboundClients maps inbound tag (e.g. "vless-in", "vless-in-2053") to the exact clients authorized on that listener.
	// If nil, activeSubs are filtered using AllowedNodeIDs against the route's entry and exit nodes.
	PerInboundClients map[string][]XrayClient
	// IranDirectEmails explicitly specifies emails authorized for Iran Direct routing on an edge node.
	IranDirectEmails []string
}

var privateDestinationIPs = []string{
	"geoip:private",
	"127.0.0.0/8",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
	"100.64.0.0/10",
	"::1/128",
	"fc00::/7",
	"fe80::/10",
}

var privateDestinationDomains = []string{
	"domain:localhost",
	"domain:local",
	"domain:internal",
}

func buildVlessRealityInbound(tag, listenIP string, port int, clients []XrayClient, rc models.RealityConfig) map[string]any {
	if listenIP == "" {
		listenIP = DefaultListenIP
	}
	if clients == nil {
		clients = []XrayClient{}
	}
	return map[string]any{
		"tag":      tag,
		"listen":   listenIP,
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
				// P0-04: Never allow empty "" shortId! Require explicit non-empty shortId.
				"shortIds": []string{rc.ShortID},
			},
		},
		"sniffing": map[string]any{
			"enabled":      true,
			"destOverride": []string{"http", "tls", "quic"},
		},
	}
}

func buildForeignOutbound(tag string, upstream *models.Node, dialHost string, dialPort int) (map[string]any, error) {
	if upstream == nil {
		return nil, errors.New("upstream foreign exit node is nil")
	}
	if !upstream.IsActive || upstream.IsKilled {
		return nil, fmt.Errorf("upstream node %s is inactive or killed", upstream.Name)
	}
	upRC := upstream.ParseRealityConfig()
	if strings.TrimSpace(upRC.CFWorkerHost) != "" || strings.TrimSpace(upRC.CFWorkerPath) != "" {
		return nil, fmt.Errorf("upstream node %s has quarantined cf_worker_host configured", upstream.Name)
	}
	bridgeSecret := strings.TrimSpace(upstream.EffectiveBridgeSecret())
	if bridgeSecret == "" {
		return nil, fmt.Errorf("upstream node %s is missing a dedicated bridge secret", upstream.Name)
	}

	upAddr := strings.TrimSpace(dialHost)
	if upAddr == "" {
		upAddr = upstream.PublicIP
		if upstream.Domain != "" {
			upAddr = upstream.Domain
		}
	}
	upPort := dialPort
	if upPort == 0 {
		upPort = BackbonePort
	}
	if upPort < 1 || upPort > 65535 {
		return nil, fmt.Errorf("invalid foreign outbound dial port %d", upPort)
	}

	// Trojan/TCP + CA-verified TLS 1.3 (strict minimum version + real exit IP SAN verification,
	// preserved even when dialing a local loopback tunnel port or kernel tunnel IP).
	return map[string]any{
		"tag":      tag,
		"protocol": "trojan",
		"settings": map[string]any{
			"servers": []map[string]any{
				{
					"address":  upAddr,
					"port":     upPort,
					"password": DeriveBackbonePassword(bridgeSecret),
				},
			},
		},
		"streamSettings": map[string]any{
			"network":  "tcp",
			"security": "tls",
			"tlsSettings": map[string]any{
				"serverName":    upstream.PublicIP,
				"minVersion":    "1.3",
				"allowInsecure": false,
				"certificates": []map[string]any{
					{
						"usage":           "verify",
						"certificateFile": CACertFile,
					},
				},
			},
			"sockopt": map[string]any{
				"tcpNoDelay":       true,
				"tcpKeepAliveIdle": 60,
			},
		},
	}, nil
}

func clientsForTargets(subs []models.Subscription, flow string, entryNodeID, exitNodeID string) []XrayClient {
	clients := make([]XrayClient, 0, len(subs))
	for _, sub := range subs {
		if len(sub.AllowedNodeIDs) > 0 {
			permitted := false
			for _, aid := range sub.AllowedNodeIDs {
				s := aid.String()
				if s == entryNodeID || (exitNodeID != "" && s == exitNodeID) {
					permitted = true
					break
				}
			}
			if !permitted {
				continue
			}
		}
		if len(sub.Profiles) > 0 {
			for _, prof := range sub.Profiles {
				if !prof.IsActive {
					continue
				}
				clients = append(clients, XrayClient{
					ID:    prof.XrayUUID.String(),
					Email: sub.ID.String(),
					Flow:  flow,
				})
			}
		} else {
			clients = append(clients, XrayClient{
				ID:    sub.XrayUUID.String(),
				Email: sub.ID.String(),
				Flow:  flow,
			})
		}
	}
	return clients
}

// BuildNodeConfig generates a fail-closed Xray-core JSON config for an Iran Edge or Foreign Exit node.
func BuildNodeConfig(node *models.Node, upstream *models.Node, activeSubs []models.Subscription, routes ...RouteTarget) ([]byte, error) {
	return BuildNodeConfigWithOptions(node, upstream, activeSubs, BuildOptions{}, routes...)
}

// BuildNodeConfigWithOptions generates a fail-closed Xray-core JSON config with explicit per-inbound filtering.
func BuildNodeConfigWithOptions(node *models.Node, upstream *models.Node, activeSubs []models.Subscription, opts BuildOptions, routes ...RouteTarget) ([]byte, error) {
	if node == nil {
		return nil, errors.New("node is nil")
	}
	if node.IsKilled {
		return nil, fmt.Errorf("node %s is in kill-switch state", node.Name)
	}
	if node.Role != "iran_edge" && node.Role != "foreign_exit" {
		return nil, fmt.Errorf("unsupported node role: %s", node.Role)
	}

	rc := node.ParseRealityConfig()
	if strings.TrimSpace(rc.CFWorkerHost) != "" || strings.TrimSpace(rc.CFWorkerPath) != "" {
		return nil, fmt.Errorf("node %s has quarantined cf_worker_host configured", node.Name)
	}

	// Validate REALITY configuration on any node that exposes a VLESS REALITY listener.
	needsRealityListener := node.Role == "iran_edge" || node.AllowDirectExit
	if needsRealityListener {
		if err := ValidateRealityConfig(rc); err != nil {
			return nil, fmt.Errorf("node %s REALITY validation failed: %w", node.Name, err)
		}
	}

	listenIP := strings.TrimSpace(node.ListenBindIP)
	if listenIP == "" {
		listenIP = DefaultListenIP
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

	var outbounds []map[string]any
	var routingRules []map[string]any

	routingRules = append(routingRules, map[string]any{
		"type":        "field",
		"inboundTag":  []string{"api"},
		"outboundTag": "api",
	})

	switch node.Role {
	case "iran_edge":
		// Collect valid active non-killed routes (fail closed on missing/killed targets).
		var usableRoutes []RouteTarget
		for _, rt := range routes {
			if !rt.Route.IsActive || rt.Foreign == nil || !rt.Foreign.IsActive || rt.Foreign.IsKilled {
				continue
			}
			usableRoutes = append(usableRoutes, rt)
		}

		useMultiRoutes := len(usableRoutes) > 0
		if !useMultiRoutes {
			if upstream == nil || !upstream.IsActive || upstream.IsKilled {
				// CRITICAL (P0-04): Fail closed! Never fall back to direct/freedom egress on an Iran edge!
				return nil, fmt.Errorf("iran_edge %s has no usable active foreign exit route or upstream", node.Name)
			}
		}

		// Collect authorized Iran Direct users (off by default per subscription).
		iranDirectUsers := opts.IranDirectEmails
		if iranDirectUsers == nil {
			for _, sub := range activeSubs {
				if sub.IranDirect {
					iranDirectUsers = append(iranDirectUsers, sub.ID.String())
				}
			}
		}

		// First outbound MUST be blackhole ("blocked") so any unmatched traffic fails closed!
		outbounds = append(outbounds, map[string]any{
			"tag":      "blocked",
			"protocol": "blackhole",
		})

		// Block private, loopback, and link-local destinations (IPv4, IPv6, internal hostnames)
		routingRules = append(routingRules,
			map[string]any{
				"type":        "field",
				"ip":          privateDestinationIPs,
				"outboundTag": "blocked",
			},
			map[string]any{
				"type":        "field",
				"domain":      privateDestinationDomains,
				"outboundTag": "blocked",
			},
		)

		if len(iranDirectUsers) > 0 {
			outbounds = append(outbounds, map[string]any{
				"tag":      "direct",
				"protocol": "freedom",
			})
			routingRules = append(routingRules,
				map[string]any{
					"type":        "field",
					"user":        iranDirectUsers,
					"domain":      []string{"regexp:.*\\.ir$", "geosite:category-ir"},
					"outboundTag": "direct",
				},
				map[string]any{
					"type":        "field",
					"user":        iranDirectUsers,
					"ip":          []string{"geoip:ir"},
					"outboundTag": "direct",
				},
			)
		}

		if useMultiRoutes {
			addedOutbounds := map[string]bool{}
			for i, rt := range usableRoutes {
				tag := rt.InboundTag
				if tag == "" {
					tag = "vless-in"
					if i > 0 {
						tag = fmt.Sprintf("vless-in-%d", rt.Route.ListenPort)
					}
				}
				var clients []XrayClient
				if opts.PerInboundClients != nil {
					clients = opts.PerInboundClients[tag]
				} else {
					clients = clientsForTargets(activeSubs, rc.Flow, node.ID.String(), rt.Foreign.ID.String())
				}
				inbounds = append(inbounds, buildVlessRealityInbound(tag, listenIP, rt.Route.ListenPort, clients, rc))

				// If route is linked to a tunnel link, enforce fail-closed: missing or unusable link
				// MUST route to "blocked" and NEVER fall through to the legacy direct upstream!
				if rt.Route.LinkID != nil {
					if !rt.Link.ServesRoute(rt.Route) || rt.Link.EdgeNodeID != node.ID || rt.Link.ExitNodeID != rt.Foreign.ID {
						routingRules = append(routingRules, map[string]any{
							"type":        "field",
							"inboundTag":  []string{tag},
							"outboundTag": "blocked",
						})
						continue
					}
					dialHost := strings.TrimSpace(rt.TunnelDialAddr)
					dialPort := rt.TunnelDialPort
					if rt.Link.Mode == models.TunnelModeKernel {
						if dialHost == "" {
							routingRules = append(routingRules, map[string]any{
								"type":        "field",
								"inboundTag":  []string{tag},
								"outboundTag": "blocked",
							})
							continue
						}
						if dialPort == 0 {
							dialPort = BackbonePort
						}
					} else {
						if dialHost == "" {
							dialHost = "127.0.0.1"
						}
						if dialPort == 0 {
							dialPort = rt.Link.LoopbackPort
						}
					}
					if dialPort < 1024 || dialPort > 65535 {
						routingRules = append(routingRules, map[string]any{
							"type":        "field",
							"inboundTag":  []string{tag},
							"outboundTag": "blocked",
						})
						continue
					}

					outTag := ForeignOutboundTag(rt.Foreign.ID.String(), rt.Link.ID.String())
					if !addedOutbounds[outTag] {
						ob, err := buildForeignOutbound(outTag, rt.Foreign, dialHost, dialPort)
						if err != nil {
							return nil, err
						}
						outbounds = append(outbounds, ob)
						addedOutbounds[outTag] = true
					}
					routingRules = append(routingRules, map[string]any{
						"type":        "field",
						"inboundTag":  []string{tag},
						"outboundTag": outTag,
					})
					continue
				}

				outTag := ForeignOutboundTag(rt.Foreign.ID.String(), "")
				if !addedOutbounds[outTag] {
					ob, err := buildForeignOutbound(outTag, rt.Foreign, "", 0)
					if err != nil {
						return nil, err
					}
					outbounds = append(outbounds, ob)
					addedOutbounds[outTag] = true
				}
				routingRules = append(routingRules, map[string]any{
					"type":        "field",
					"inboundTag":  []string{tag},
					"outboundTag": outTag,
				})
			}
		} else {
			var clients []XrayClient
			if opts.PerInboundClients != nil {
				clients = opts.PerInboundClients["vless-in"]
			} else {
				clients = clientsForTargets(activeSubs, rc.Flow, node.ID.String(), upstream.ID.String())
			}
			inbounds = append(inbounds, buildVlessRealityInbound("vless-in", listenIP, node.XrayPort, clients, rc))

			ob, err := buildForeignOutbound("foreign-exit", upstream, "", 0)
			if err != nil {
				return nil, err
			}
			outbounds = append(outbounds, ob)
			routingRules = append(routingRules, map[string]any{
				"type":        "field",
				"inboundTag":  []string{"vless-in"},
				"outboundTag": "foreign-exit",
			})
		}

		// Explicit catch-all block rule at the end so unmatched traffic never escapes locally.
		routingRules = append(routingRules, map[string]any{
			"type":        "field",
			"network":     "tcp,udp",
			"outboundTag": "blocked",
		})

	case "foreign_exit":
		bridgeSecret := strings.TrimSpace(node.EffectiveBridgeSecret())
		if bridgeSecret == "" {
			return nil, fmt.Errorf("foreign_exit %s requires a dedicated bridge_secret (node-ID fallback removed)", node.Name)
		}

		// Dedicated Trojan/TLS 1.3 backbone inbound using separated bridge cert/key (P0-03).
		buildBackboneInbound := func(ibTag, bindAddr string) map[string]any {
			return map[string]any{
				"tag":      ibTag,
				"listen":   bindAddr,
				"port":     BackbonePort,
				"protocol": "trojan",
				"settings": map[string]any{
					"clients": []map[string]any{
						{"password": DeriveBackbonePassword(bridgeSecret)},
					},
				},
				"streamSettings": map[string]any{
					"network":  "tcp",
					"security": "tls",
					"tlsSettings": map[string]any{
						"minVersion": "1.3",
						"certificates": []map[string]any{
							{
								"certificateFile": BridgeCertFile,
								"keyFile":         BridgeKeyFile,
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
		inbounds = append(inbounds, buildBackboneInbound("backbone-in", listenIP))
		// If ListenBindIP is a specific non-wildcard non-loopback IP, also bind 127.0.0.1:2087
		// so the local exit tunnel agent can always forward verified streams to Xray locally.
		if listenIP != "0.0.0.0" && listenIP != "::" && listenIP != "127.0.0.1" && listenIP != "::1" {
			inbounds = append(inbounds, buildBackboneInbound("backbone-local-in", "127.0.0.1"))
		}

		// P0-04: Foreign exits are bridge-only by default! Only attach a direct VLESS listener if explicitly enabled.
		if node.AllowDirectExit {
			var clients []XrayClient
			if opts.PerInboundClients != nil {
				clients = opts.PerInboundClients["vless-in"]
			} else {
				clients = clientsForTargets(activeSubs, rc.Flow, node.ID.String(), node.ID.String())
			}
			inbounds = append(inbounds, buildVlessRealityInbound("vless-in", listenIP, node.XrayPort, clients, rc))
		}

		outbounds = append(outbounds,
			map[string]any{
				"tag":      "direct",
				"protocol": "freedom",
				"settings": map[string]any{
					"domainStrategy": "UseIPv4",
				},
			},
			map[string]any{
				"tag":      "blocked",
				"protocol": "blackhole",
			},
		)

		routingRules = append(routingRules,
			map[string]any{
				"type":        "field",
				"ip":          privateDestinationIPs,
				"outboundTag": "blocked",
			},
			map[string]any{
				"type":        "field",
				"domain":      privateDestinationDomains,
				"outboundTag": "blocked",
			},
			map[string]any{
				"type":        "field",
				"protocol":    []string{"bittorrent"},
				"outboundTag": "blocked",
			},
		)
	}

	// On Iran edge, "AsIs" forwards domain names through the encrypted bridge so Iran never resolves filtered domains.
	// On Foreign exit, "IPIfNonMatch" resolves domains so private/loopback/link-local targets are denied even via DNS.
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

// RegionToFlag converts a 2-letter ISO country/region code into a flag emoji.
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

// BuildVlessRealityURI generates a standard vless:// URI compatible with v2rayN, Hiddify, v2rayNG, and v2RayTun.
func BuildVlessRealityURI(node *models.Node, sub *models.Subscription) string {
	remark := fmt.Sprintf("Atlas - %s", RegionToFlag(node.Region))
	return BuildVlessRealityURIWithPortAndRemark(node, sub, node.XrayPort, remark)
}

// BuildVlessRealityURIWithPortAndRemark builds a properly host/port-joined (IPv4 + IPv6) and escaped vless:// URI.
func BuildVlessRealityURIWithPortAndRemark(node *models.Node, sub *models.Subscription, port int, remark string) string {
	return BuildVlessRealityURIWithCredential(node, sub.XrayUUID.String(), port, remark)
}

// BuildVlessRealityURIWithCredential builds a vless:// URI for a specific credential UUID (supports per-device profiles).
func BuildVlessRealityURIWithCredential(node *models.Node, credentialUUID string, port int, remark string) string {
	rc := node.ParseRealityConfig()
	host := strings.TrimSpace(node.PublicIP)
	if strings.TrimSpace(node.Domain) != "" {
		host = strings.TrimSpace(node.Domain)
	}
	hostPort := net.JoinHostPort(host, strconv.Itoa(port))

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

	return fmt.Sprintf("vless://%s@%s?%s#%s",
		url.PathEscape(credentialUUID),
		hostPort,
		params.Encode(),
		url.PathEscape(remark),
	)
}
