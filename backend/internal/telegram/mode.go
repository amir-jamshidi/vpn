package telegram

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

// BotMode governs what operations the Telegram bot and web console permit.
// Safe default is ModeDisabled (no purchases, top-ups, or trial grants).
type BotMode string

const (
	ModeDisabled    BotMode = "disabled"
	ModeSupportOnly BotMode = "support_only"
	ModeSandbox     BotMode = "sandbox"
	ModeLiveStars   BotMode = "live_stars"
	ModeLiveCard    BotMode = "live_card"
)

// ModeConfig holds validated runtime gating settings loaded from environment variables.
type ModeConfig struct {
	Mode             BotMode
	SandboxAllowlist map[int64]bool
	OwnerID          int64
}

// ParseBotMode validates an explicit mode string. Empty string resolves to ModeDisabled.
func ParseBotMode(raw string) (BotMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "disabled", "off", "false":
		return ModeDisabled, nil
	case "support_only", "support":
		return ModeSupportOnly, nil
	case "sandbox", "test":
		return ModeSandbox, nil
	case "live_stars", "stars":
		return ModeLiveStars, nil
	case "live_card", "card":
		return ModeLiveCard, nil
	default:
		return "", errors.New("invalid TELEGRAM_BOT_MODE: must be one of disabled, support_only, sandbox, live_stars, live_card")
	}
}

// LoadModeConfigFromEnv resolves the bot mode safely.
// If TELEGRAM_BOT_ENABLED != "true" and TELEGRAM_BOT_MODE is empty, mode is disabled.
// Sandbox mode requires a non-empty allowlist (TELEGRAM_SANDBOX_USER_IDS or TELEGRAM_TEST_USER_IDS).
func LoadModeConfigFromEnv() (ModeConfig, error) {
	enabledEnv := strings.EqualFold(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_ENABLED")), "true")
	rawMode := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_MODE"))
	if rawMode == "" {
		if !enabledEnv {
			return ModeConfig{Mode: ModeDisabled}, nil
		}
		// Even when TELEGRAM_BOT_ENABLED=true, default safely to support_only unless explicitly opted into another mode.
		rawMode = string(ModeSupportOnly)
	}
	mode, err := ParseBotMode(rawMode)
	if err != nil {
		return ModeConfig{}, err
	}
	if !enabledEnv && mode != ModeDisabled {
		mode = ModeDisabled
	}

	owner, _ := strconv.ParseInt(strings.TrimSpace(os.Getenv("TELEGRAM_OWNER_ID")), 10, 64)
	allow := ParseIDAllowlist(os.Getenv("TELEGRAM_SANDBOX_USER_IDS"))
	if len(allow) == 0 {
		allow = ParseIDAllowlist(os.Getenv("TELEGRAM_TEST_USER_IDS"))
	}

	if mode == ModeSandbox && len(allow) == 0 {
		return ModeConfig{}, errors.New("sandbox mode requires non-empty TELEGRAM_SANDBOX_USER_IDS (or TELEGRAM_TEST_USER_IDS)")
	}
	return ModeConfig{
		Mode:             mode,
		SandboxAllowlist: allow,
		OwnerID:          owner,
	}, nil
}

// ParseIDAllowlist parses a comma/whitespace-separated list of positive Telegram user IDs.
func ParseIDAllowlist(raw string) map[int64]bool {
	out := map[int64]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	}) {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err == nil && id > 0 {
			out[id] = true
		}
	}
	return out
}

func (m BotMode) SalesAllowed() bool {
	return m == ModeSandbox || m == ModeLiveStars || m == ModeLiveCard
}

func (m BotMode) CardPaymentsAllowed() bool {
	return m == ModeSandbox || m == ModeLiveCard
}

func (m BotMode) StarsPaymentsAllowed() bool {
	return m == ModeSandbox || m == ModeLiveStars
}

func (m BotMode) TopupAllowed() bool {
	return m == ModeSandbox || m == ModeLiveCard
}

func (m BotMode) TrialAllowed() bool {
	return m == ModeSandbox || m == ModeLiveStars || m == ModeLiveCard
}

func (m BotMode) IsSandbox() bool {
	return m == ModeSandbox
}

// CanUserInteract checks whether telegramUserID is allowed to create an account or interact in the current mode.
func (mc ModeConfig) CanUserInteract(telegramUserID int64) bool {
	switch mc.Mode {
	case ModeDisabled:
		return false
	case ModeSandbox:
		if len(mc.SandboxAllowlist) == 0 {
			return false
		}
		return mc.SandboxAllowlist[telegramUserID]
	default:
		return telegramUserID > 0
	}
}
