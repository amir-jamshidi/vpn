package xray

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/atlasvpn/backend/internal/models"
)

// MihomoProxyEntry represents one authorized VLESS REALITY proxy entry for Mihomo YAML generation (P1-08).
type MihomoProxyEntry struct {
	Name        string
	Server      string
	Port        int
	UUID        string
	SNI         string
	Flow        string
	Fingerprint string
	PublicKey   string
	ShortID     string
}

// NewMihomoProxyEntry converts a Node + credential + port + remark into a normalized Mihomo proxy entry.
func NewMihomoProxyEntry(node *models.Node, credentialUUID string, port int, remark string) MihomoProxyEntry {
	rc := node.ParseRealityConfig()
	host := strings.TrimSpace(node.PublicIP)
	if strings.TrimSpace(node.Domain) != "" {
		host = strings.TrimSpace(node.Domain)
	}
	return MihomoProxyEntry{
		Name:        strings.TrimSpace(remark),
		Server:      host,
		Port:        port,
		UUID:        strings.TrimSpace(credentialUUID),
		SNI:         strings.TrimSpace(rc.SNI),
		Flow:        strings.TrimSpace(rc.Flow),
		Fingerprint: strings.TrimSpace(rc.Fingerprint),
		PublicKey:   strings.TrimSpace(rc.PublicKey),
		ShortID:     strings.TrimSpace(rc.ShortID),
	}
}

// yamlQuote safely double-quotes a string for YAML 1.2 so Persian text, leading-zero hex short-ids
// (e.g. "0012ab34"), colons, and special characters are NEVER misinterpreted as numbers or YAML syntax.
func yamlQuote(s string) string {
	return strconv.Quote(s)
}

// BuildMihomoYAML serializes a complete, self-contained Mihomo (Clash Meta) YAML profile for FlClash,
// Clash Verge Rev, and Hiddify without external converters, remote rule downloads, direct fallback,
// or skip-cert-verify (P1-08).
func BuildMihomoYAML(groupName string, entries []MihomoProxyEntry) string {
	if strings.TrimSpace(groupName) == "" {
		groupName = "AtlasVPN"
	}

	// Ensure deterministic unique proxy names even if two routes share a display name.
	seenNames := map[string]int{}
	uniqueNames := make([]string, 0, len(entries))
	normalized := make([]MihomoProxyEntry, 0, len(entries))
	for i, e := range entries {
		base := strings.TrimSpace(e.Name)
		if base == "" {
			base = fmt.Sprintf("Atlas-%d", i+1)
		}
		cnt := seenNames[base]
		seenNames[base] = cnt + 1
		name := base
		if cnt > 0 {
			name = fmt.Sprintf("%s (%d)", base, cnt+1)
		}
		e.Name = name
		uniqueNames = append(uniqueNames, name)
		normalized = append(normalized, e)
	}

	var b strings.Builder
	b.WriteString("mixed-port: 7890\n")
	b.WriteString("allow-lan: false\n")
	b.WriteString("mode: rule\n")
	b.WriteString("log-level: warning\n")
	b.WriteString("ipv6: false\n")
	b.WriteString("dns:\n")
	b.WriteString("  enable: true\n")
	b.WriteString("  enhanced-mode: fake-ip\n")
	b.WriteString("  fake-ip-range: 198.18.0.1/16\n")
	b.WriteString("  nameserver:\n")
	b.WriteString("    - 1.1.1.1\n")
	b.WriteString("    - 8.8.8.8\n")
	b.WriteString("proxies:\n")
	for _, p := range normalized {
		b.WriteString("  - name: " + yamlQuote(p.Name) + "\n")
		b.WriteString("    type: vless\n")
		b.WriteString("    server: " + yamlQuote(p.Server) + "\n")
		b.WriteString(fmt.Sprintf("    port: %d\n", p.Port))
		b.WriteString("    uuid: " + yamlQuote(p.UUID) + "\n")
		b.WriteString("    network: tcp\n")
		b.WriteString("    tls: true\n")
		b.WriteString("    udp: true\n")
		if p.Flow != "" {
			b.WriteString("    flow: " + yamlQuote(p.Flow) + "\n")
		}
		b.WriteString("    servername: " + yamlQuote(p.SNI) + "\n")
		if p.Fingerprint != "" {
			b.WriteString("    client-fingerprint: " + yamlQuote(p.Fingerprint) + "\n")
		}
		b.WriteString("    reality-opts:\n")
		b.WriteString("      public-key: " + yamlQuote(p.PublicKey) + "\n")
		b.WriteString("      short-id: " + yamlQuote(p.ShortID) + "\n")
	}
	b.WriteString("proxy-groups:\n")
	b.WriteString("  - name: " + yamlQuote(groupName) + "\n")
	b.WriteString("    type: select\n")
	b.WriteString("    proxies:\n")
	for _, name := range uniqueNames {
		b.WriteString("      - " + yamlQuote(name) + "\n")
	}
	b.WriteString("rules:\n")
	b.WriteString("  - MATCH," + groupName + "\n")
	return b.String()
}
