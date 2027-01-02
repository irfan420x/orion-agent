// Package config loads Orion configuration from JSON, with environment
// overrides. Provider selection lives here and nowhere else.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/controlui"
	"github.com/irfan/orion/internal/debug"
	"github.com/irfan/orion/internal/egress"
	"github.com/irfan/orion/internal/filelock"
	"github.com/irfan/orion/internal/sandbox"
)

// Caps defaults: the size limits on tool results and conversation
// history. These are the policy values; the enforcement lives in
// internal/tools (Registry.Execute) and internal/core (trimHistory).
//
// DefaultMaxToolResultBytes mirrors tools.DefaultMaxToolResultBytes:
// keep the two in sync — the config value is the cap each agent
// passes per-execute (per-chat S5), the tools value is what a
// registry enforces for agent-less callers (CLI, direct use, tests).
// 256 KiB: the same default web_fetch already used, so one tool
// result costs at most ~64K estimated tokens and can never by
// itself exhaust a provider context window.
//
// DefaultMaxHistoryTokens is the FAIL-CLOSED fallback history
// budget (32768 tokens) used only when the active provider
// declares no context window at all (internal/core
// maxHistoryTokens, leg 3). It is NOT the default budget any
// more: config defaults MaxHistoryTokens to 0 (auto), and the
// agent derives half the provider's declared window instead.
// The old rationale generalises: half a window leaves headroom
// for the tool definitions, the completion, and the ~4
// chars/token estimate being rough (CountTokens under-counts
// dense text).
const (
	DefaultMaxToolResultBytes = 256 * 1024
	DefaultMaxHistoryTokens   = 32768
	// DefaultPerChatDailyTokenBudget is the per-chat daily token
	// budget (P2-O9): one Telegram chat may consume this many tokens
	// per budget day (BudgetTimezone, UTC by default) before the
	// budget check refuses further turns.
	// The default is 0 (unlimited) — owner order 2026-12-11: no
	// daily limit by default, like Orion Core. A finite cap is opt-in
	// via per_chat_daily_token_budget in config or /budget <number>
	// (1000-10000000); the usage alert threshold stays a separate,
	// info-only knob that never refuses a turn.
	DefaultPerChatDailyTokenBudget = 0
	// DefaultPerTurnTokenCeiling is the per-turn aggregate token
	// ceiling (token contract D1 value, 65,536): one turn stops
	// gracefully before further spend once its cumulative reported
	// usage reaches the ceiling. Config per_turn_token_ceiling:
	// 0 = this default, negative = off, else 1000-10000000.
	DefaultPerTurnTokenCeiling = 65536
	// DefaultAllowAllTelegramWindowMinutes is how long the
	// allow_all_telegram_chats opt-in stays effective (P2-O5): 10
	// minutes from daemon start, per the audit's suggestion — long
	// enough to send /whoami and learn your chat ID, short enough
	// that a forgotten opt-in cannot leave the bot open forever.
	// internal/messaging mirrors this as DefaultAllowAllWindow;
	// keep the two in sync.
	DefaultAllowAllTelegramWindowMinutes = 10
)

const (
	minMaxToolResultBytes = 1024
	maxMaxToolResultBytes = 10 * 1024 * 1024 // matches web_fetch's max_bytes ceiling
	minMaxHistoryTokens   = 1024             // system prompt alone is ~600 tokens
	maxMaxHistoryTokens   = 1000000
)

// knownProviders is the set of provider names the model layer
// supports. Config and model must agree here; a name outside this set
// can never produce a working provider. It is unexported (and only
// ever read through KnownProvider/KnownProviderNames) so no other
// package can mutate the provider set.
//
// KnownProvider reports whether name (case-insensitive) is a
// supported provider.
func KnownProvider(name string) bool {
	return knownProviders[strings.ToLower(strings.TrimSpace(name))]
}

// KnownProviderNames returns the supported provider names, sorted, as
// a fresh slice: mutating the result cannot affect the provider set.
func KnownProviderNames() []string {
	names := make([]string, 0, len(knownProviders))
	for name := range knownProviders {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

var knownProviders = map[string]bool{
	"custom":     true,
	"openai":     true,
	"deepseek":   true,
	"anthropic":  true,
	"ollama":     true,
	"openrouter": true,
	"or-free":    true,
}

// providerNeedsAPIKey reports whether the named provider refuses to
// run without an API key. Ollama and or-free are local and need
// none; custom's key is optional (local endpoints need none, a
// hosted OpenAI-compatible endpoint can be given one).
func providerNeedsAPIKey(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "openai", "deepseek", "anthropic", "openrouter":
		return true
	default:
		return false
	}
}

// telegramTokenPattern matches a Telegram bot token: a numeric bot id,
// a colon, and a secret of 20-64 characters. The secret length is a
// range, not an exact count: Telegram's token shape has changed before
// and may change again, so an exact length would reject future valid
// tokens. Tokens shorter than 20 or longer than 64 characters, or with
// characters outside the token alphabet, can never authenticate.
var telegramTokenPattern = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]{20,64}$`)

// MaxAPIKeysPerProvider caps one provider's credential pool
// (api_key + api_keys). Rotation tries each key at most once per
// request, so the cap bounds how many rejected-credential
// requests one turn can make against a provider; 16 is far above
// any sane pool and catches a config generated by accident.
const MaxAPIKeysPerProvider = 16

// ProviderConfig mirrors model.ProviderConfig to avoid a config -> model
// import cycle in the other direction (model stays dependency-free).
// config.ProviderConfig and model.ProviderConfig have identical fields;
// convert explicitly at the boundary in core.
type ProviderConfig struct {
	Name string `json:"name"`
	// APIKey is the primary credential. APIKeys holds additional
	// credentials for the same provider (P2-4): the pool is
	// APIKey first, then APIKeys in listed order, and an
	// auth/rate-limit rejection rotates to the next key. Either
	// field alone is complete — existing single-key configs load
	// and save unchanged (api_keys is omitted when empty).
	APIKey  string   `json:"api_key"`
	APIKeys []string `json:"api_keys,omitempty"`
	BaseURL string   `json:"base_url"`
	Model   string   `json:"model"`
	// FreePool opts this entry into the native free-pool router
	// (M-H4, openrouter only). Disabled (zero value) keeps the
	// pinned Model exactly as before. model.FreePoolConfig
	// mirrors this type; keep the two in sync.
	// Pointer so an absent block stays absent on save (a struct
	// value would serialise as "free_pool":{} on every entry).
	FreePool *FreePoolConfig `json:"free_pool,omitempty"`
}

// FreePoolConfig mirrors model.FreePoolConfig (config stays
// model-free to avoid an import cycle; the app converts at the
// boundary). Bounds mirror model.ValidateFreePool — keep in sync.
type FreePoolConfig struct {
	Enabled         bool  `json:"enabled,omitempty"`
	MaxAttempts     int   `json:"max_attempts,omitempty"`
	RefreshSeconds  int   `json:"refresh_seconds,omitempty"`
	CooldownSeconds int   `json:"cooldown_seconds,omitempty"`
	RequireTools    *bool `json:"require_tools,omitempty"`
}

// validateFreePool checks one entry's free_pool block: bounds,
// openrouter-only, and a key when enabled (discovery and chat
// both need it — an enabled pool without a key can never run, so
// it fails at load like an incomplete custom entry).
func validateFreePool(key, entryName string, p ProviderConfig) error {
	if p.FreePool == nil {
		return nil
	}
	fp := *p.FreePool
	if fp.MaxAttempts < 0 || fp.MaxAttempts > 8 {
		return fmt.Errorf("config: provider %q free_pool.max_attempts must be 0 (all ranked models) or 1-8, got %d", key, fp.MaxAttempts)
	}
	if fp.RefreshSeconds != 0 && (fp.RefreshSeconds < 60 || fp.RefreshSeconds > 3600) {
		return fmt.Errorf("config: provider %q free_pool.refresh_seconds must be 0 (default 600) or 60-3600, got %d", key, fp.RefreshSeconds)
	}
	if fp.CooldownSeconds != 0 && (fp.CooldownSeconds < 10 || fp.CooldownSeconds > 3600) {
		return fmt.Errorf("config: provider %q free_pool.cooldown_seconds must be 0 (default 300) or 10-3600, got %d", key, fp.CooldownSeconds)
	}
	if fp.Enabled && entryName != "openrouter" {
		return fmt.Errorf("config: provider %q free_pool is only supported on the openrouter provider", key)
	}
	if fp.Enabled && !p.HasAPIKey() {
		return fmt.Errorf("config: provider %q free_pool requires an API key (set providers.%s.api_key or api_keys)", key, key)
	}
	return nil
}

// Keys returns the provider's credential pool in rotation order:
// APIKey first, then APIKeys in listed order, each trimmed, with
// empty entries dropped and duplicates removed. A keyless
// provider returns an empty slice. model.ProviderConfig.Keys
// mirrors this normalisation; keep the two in sync.
func (p ProviderConfig) Keys() []string {
	var keys []string
	seen := map[string]bool{}
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		keys = append(keys, k)
	}
	add(p.APIKey)
	for _, k := range p.APIKeys {
		add(k)
	}
	return keys
}

// HasAPIKey reports whether the provider has at least one
// credential configured, in either field.
func (p ProviderConfig) HasAPIKey() bool {
	return len(p.Keys()) > 0
}

// Config is the whole Orion configuration.
type Config struct {
	DefaultProvider string                    `json:"default_provider"`
	Providers       map[string]ProviderConfig `json:"providers"`
	Model           string                    `json:"model"`
	// FallbackProviders is the ordered list of providers a failed
	// turn may continue on, AFTER the daemon default (the default
	// is always the chain head — listing it here again is a
	// no-op, not an error). Empty (the default) means no fallback:
	// a provider failure fails the turn, exactly as before.
	// Fallback is opt-in config, never a surprise: configuring
	// the chain IS the confirmation for automatic switches (no
	// cost-confirm is asked mid-turn), and the chain order is
	// the operator's explicit priority. Each entry must be a
	// known, configured provider (Validate enforces it).
	FallbackProviders []string `json:"fallback_providers"`
	// ProviderAliases maps short names to routes: an alias value
	// is a provider name ("ollama") or a provider/model route
	// ("deepseek/deepseek-v4-pro"). Aliases resolve in /model
	// and in the fallback factory's route parsing. An alias must
	// not shadow a real provider name, and its target must be a
	// known, configured provider (Validate enforces both).
	ProviderAliases map[string]string `json:"provider_aliases"`
	// AccessMode is the one shared owner security mode
	// (access_mode: "default"|"full"; absent = default). Default
	// is strong security: sensitive paths blocked/gated with a
	// plain fallback message. Full is full access: Orion is the
	// laptop's main user, sensitive paths enter, critical
	// actions still ask (permission gate unchanged). Toggle with
	// `orion access-mode default|full|status`; restart to apply.
	AccessMode    accessmode.Mode `json:"access_mode,omitempty"`
	TelegramToken string          `json:"telegram_token"`
	// TelegramAllowedChats is the allowlist of Telegram chat IDs that
	// may drive the agent. When non-empty, the gateway drops messages
	// from any other chat before the handler runs: without it, anyone
	// who discovers the bot username could run the OS agent (including
	// shell_exec). When empty, the daemon refuses to start polling
	// unless TelegramOwnerID is set (owner-only) or
	// AllowAllTelegramChats is set — an empty allowlist must never
	// silently mean "everyone" (the gateway itself also fails
	// closed, P0 #9).
	TelegramAllowedChats []int64 `json:"telegram_allowed_chats"`
	// TelegramOwnerID is the explicit owner Telegram USER ID
	// (positive; in a private chat it equals the chat ID). The
	// owner alone may run daemon-wide operations (/restart,
	// /budget, /rules, approval taps for others). Set it so
	// ownership is a named fact: reordering TelegramAllowedChats
	// can then never silently transfer it. When unset (0), the
	// owner falls back to the first positive TelegramAllowedChats
	// entry (backward compatibility with existing configs); when
	// both are empty there is no owner and owner-only operations
	// are refused for everyone. The owner always passes the
	// gateway's chat/sender checks, so telegram_owner_id alone
	// (empty allowlist) is a complete fail-closed configuration.
	// See messaging.ResolveOwnerID.
	TelegramOwnerID int64 `json:"telegram_owner_id"`
	// AllowAllTelegramChats explicitly permits ANY Telegram chat to
	// drive the agent even when TelegramAllowedChats is empty.
	// Default false. Only set this to true if you really mean it:
	// anyone who discovers the bot username can then run the OS
	// agent, including shell_exec. The safe path is to leave this
	// false and list your chat IDs in TelegramAllowedChats (send
	// /whoami to the bot to learn your chat ID).
	//
	// TIME-BOXED (P2-O5): the opt-in is NOT permanent. It stays
	// effective only for AllowAllTelegramChatsWindowMinutes (default
	// 10) from daemon start; after that the gateway refuses every
	// chat until the daemon is restarted with a real allowlist.
	// The opt-in exists so a first-time operator can discover their
	// chat ID — it must never be left on as a permanent open door.
	AllowAllTelegramChats bool `json:"allow_all_telegram_chats"`
	// AllowAllTelegramChatsWindowMinutes bounds the allow-all opt-in
	// window in minutes (see AllowAllTelegramChats). 0 means the
	// default (10 minutes); the valid range is 1-120. It is read
	// through AllowAllWindow, which applies the default.
	AllowAllTelegramChatsWindowMinutes int    `json:"allow_all_telegram_chats_window_minutes"`
	DataDir                            string `json:"data_dir"`
	MaxSteps                           int    `json:"max_steps"`
	// SoftStepBudget is the M-H7 cost guide: past this many steps
	// in one turn the model gets one wrap-up notice (a tool-heavy
	// turn escalates the budget in tiers first, D). It never stops
	// a turn — MaxSteps stays the only hard cap. 0 means the
	// default (8, see internal/core); 1-200 sets it explicitly;
	// any negative value turns it OFF (no notice). A value at or
	// past MaxSteps also disables it
	// effectively: its notice could never fire before the hard
	// cap ends the turn.
	SoftStepBudget int `json:"soft_step_budget,omitempty"`
	TimeoutSeconds int `json:"timeout_seconds"`
	// MaxToolResultBytes caps the bytes of any single tool result
	// that reach the model for this agent (passed per-execute to
	// the tools registry choke point; see TruncateToolResult).
	// Bulk-producing tools have tighter per-tool budgets under this
	// ceiling (M-H6, see tools.CapForTool); raising this value
	// scales those model-visible budgets up and lowering it scales
	// them down. Named residual: file_read's read budget and
	// shell_exec's capture self-bound stay registry-global
	// (resultCapAware), so they do not follow this per-agent value.
	// Results over the cap keep
	// their head (40%) and tail (60%) with a "[truncated: omitted
	// ...]" note between them carrying the omitted and original
	// sizes, never dropped and never an error.
	MaxToolResultBytes int `json:"max_tool_result_bytes"`
	// MaxHistoryTokens caps the estimated tokens of the conversation
	// history fed to the provider on each step (system prompt +
	// recent history + recall injection + in-turn messages).
	// 0 means AUTO: the agent derives half the active provider's
	// declared context window (see internal/model ContextWindow
	// and internal/core maxHistoryTokens); an explicit value
	// overrides the derivation. Over-budget history is trimmed
	// oldest-first in the agent loop (never the system prompt,
	// never the latest user turn, never breaking a
	// tool-call/tool-result pair).
	MaxHistoryTokens int `json:"max_history_tokens"`
	// PerChatDailyTokenBudget caps the tokens one Telegram chat may
	// consume per budget day (P2-O9; enforced by internal/budget).
	// The default is DefaultPerChatDailyTokenBudget (0, unlimited —
	// owner order 2026-12-11); a finite cap is opt-in. 0 disables
	// the budget for every chat (unlimited); the valid range for a
	// set budget is 1000-10000000. The budget is per chat, so one
	// chat cannot spend the daemon's whole allowance, and it resets
	// at midnight in BudgetTimezone.
	PerChatDailyTokenBudget int `json:"per_chat_daily_token_budget"`
	// BudgetTimezone is the IANA zone whose calendar day the daily
	// token budget (and the watcher daily allowance and budget
	// notice dedup, which follow the same day) resets on (F-08):
	// "" or "UTC" is the legacy UTC day, byte-identical for
	// existing installs; "Asia/Singapore" resets at local midnight
	// instead of 08:00 local. "Local" is rejected (host zone, not
	// IANA). An invalid zone fails Load/Save loudly — the daemon
	// refuses to start rather than silently staying on UTC.
	// Switch-day rule: the persisted budget.json day is compared
	// against today in the new zone; equal carries usage over,
	// different loads empty (worst case one extra day's allowance
	// on switch day). Do not hand-edit budget.json.
	BudgetTimezone string `json:"budget_timezone,omitempty"`
	// PerTurnTokenCeiling caps the cumulative tokens one turn may
	// spend across all its provider calls (main loop + side
	// channel). 0 means DefaultPerTurnTokenCeiling (65,536) as a
	// progress checkpoint: while successful tools yield new evidence it
	// auto-extends instead of stopping mid-work (Irfan
	// 2027-01-01), and hard-stops only with no progress since
	// the last extension. A negative value disables the ceiling;
	// a positive value sets it explicitly (1000-10000000) and is
	// a hard cap that progress never extends. Unlike the daily
	// budget this binds every channel, CLI included.
	PerTurnTokenCeiling int `json:"per_turn_token_ceiling,omitempty"`
	// DailyBudgetAlertThresholdTokens is the per-chat daily usage
	// threshold (F-A18-11, rc24) at which the owner is notified
	// once per chat per day via Telegram: when a chat's recorded
	// usage for the budget day reaches this many tokens, the daemon
	// sends the owner one alert naming the chat, its usage and
	// the threshold, and does not alert again for that chat until
	// the next budget day. It is an ABSOLUTE token count, not a
	// percentage of the budget — so it works exactly the same
	// whether the budget is finite or unlimited (0): an
	// unlimited budget still alerts, it just never refuses a
	// turn. 0 disables the alert (the default: no alert is ever
	// sent). The valid range when set is 1-10000000. The
	// "alerted today" state is persisted with the usage in
	// <dataDir>/budget.json, so a daemon restart does not
	// re-alert for a day that already alerted, and the flag
	// resets with the budget day like the usage does.
	DailyBudgetAlertThresholdTokens int `json:"daily_budget_alert_threshold_tokens"`
	// Temperature, when set, is passed to the provider on every call.
	// Nil means the provider default. 0 requests deterministic output
	// (used by the live-model E2E test); the valid range is 0-2.
	Temperature *float64 `json:"temperature,omitempty"`

	// TelegramFooter, when set, is the default for the per-chat
	// runtime footer on final Telegram replies (see
	// internal/messaging.FormatFooter and the /footer command). Nil
	// means ON (the footer is shown unless a chat turns it off with
	// /footer off). A per-chat override in the session store wins
	// over this default.
	TelegramFooter *bool `json:"telegram_footer,omitempty"`

	// FooterTrustState, when set false, stops stamping the
	// sandbox/redaction trust state onto turn stats (M-G5). The
	// state is log-only now (turn log sandbox=/redaction= tags;
	// the reply footer shows tokens + cache hit, plus the routed
	// model on custom aggregator turns), so this
	// controls whether those log tags are written. Nil means ON.
	FooterTrustState *bool `json:"footer_trust_state,omitempty"`

	// PriceRefresh, when set false, opts out of the daemon-startup
	// live price refresh (M-F2): no request is made to
	// openrouter.ai and /usage prices from the dated built-in
	// table (with its staleness warning). Nil (the default) means
	// the refresh runs — but only when openrouter/or-free is
	// actually in play (see ShouldRefreshPrices); a local-only
	// config never egresses for prices. ORION_PRICE_REFRESH=off
	// is the env form of the opt-out.
	PriceRefresh *bool `json:"price_refresh,omitempty"`

	// Sandbox configures sandbox mode for shell_exec (user+mount
	// namespace chroot; see internal/sandbox). Default (owner
	// option KA, superseding the 2026-12-14 default-off in the
	// bwrap-available case only): ON when bwrap is available
	// on this host, OFF with a loud warning (warn-and-run)
	// when bwrap is missing. An explicit sandbox.enabled in the
	// config file always wins over the default — an owner's
	// explicit off is never flipped — and ORION_SANDBOX=on|off
	// wins over both. When enabled, shell_exec runs confined
	// to Sandbox.Root/work, and a command whose sandbox cannot
	// be established is REFUSED (fail-closed) unless
	// sandbox.allow_unsandboxed_fallback is explicitly true, and
	// a command whose seccomp filter cannot be applied is
	// REFUSED unless sandbox.allow_without_seccomp is explicitly
	// true. Toggle with `orion sandbox on|off|status`.
	Sandbox sandbox.Config `json:"sandbox"`

	// Media configures Telegram file delivery: when the agent's reply
	// contains a MEDIA:<path> line, the gateway uploads the file to
	// the chat instead of showing the tag (see internal/messaging).
	// Enabled by default; set media.enabled=false to disable
	// extraction entirely (tags stay as visible text).
	Media MediaDeliveryConfig `json:"media"`

	// TrustedEgressCIDRs lists CIDR ranges this deployment's egress
	// DNS may map public hosts into (for example, this deployment's
	// egress-gateway range 198.18.31.0/24). Addresses in these ranges count
	// as public for web_fetch's SSRF guard, even though they would
	// otherwise be refused. Empty (the default) is strict: no
	// exception, and 198.18.0.0/15 is treated as non-public. Only
	// list ranges the deployment actually controls: anything listed
	// here becomes fetchable by the model. Bounds (enforced at load,
	// internal/egress): no /0, nothing intersecting loopback,
	// cloud-metadata, 0.0.0.0/8 or ::/128, link-local, or multicast,
	// and nothing broader than /8 (IPv4) or /16 (IPv6) — a trusted
	// range must never be able to disable the SSRF guard. Private
	// LAN subnets, narrow ULA subnets, and 198.18.0.0/15 subnets
	// remain listable; an IPv4-mapped spelling (::ffff:192.168.1.0/120)
	// is normalised to its IPv4 range.
	TrustedEgressCIDRs []string `json:"trusted_egress_cidrs"`

	// TrustedProxies is the SEPARATE operator declaration of
	// proxies web_fetch/web_search/location may use (F-23):
	// hostname, host:port, IP, or CIDR entries. It is not
	// trusted_egress_cidrs (fetchable TARGET ranges) — proxy
	// trust is the opposite direction. Empty (the default) is
	// fail-closed: when a proxy is selected for a URL (e.g.
	// from HTTPS_PROXY) and is not declared here, the proxy
	// path is refused with a named reason; with no proxy
	// selected, the direct pinned path is unchanged. A
	// loopback/private egress proxy must be declared
	// explicitly (e.g. "127.0.0.1:3128") or fetches through it
	// stop working. /0 and wildcard/URL entries are rejected
	// at load (internal/egress). A declared proxy's own target
	// resolution is trusted by declaration — Orion cannot pin
	// what the proxy resolves.
	TrustedProxies []string `json:"trusted_proxies"`

	// ImageGeneration configures the image_generate tool (P2-8a).
	// Nil (absent — the default) means the tool is OFF: it stays
	// registered and catalogued, but every call returns a clear
	// "not configured" error and no request is ever made (the
	// API-tools-OFF-without-keys rule — image generation spends
	// money, so it is opt-in config, never a surprise). When set,
	// it names a configured provider whose base URL and credential
	// pool are reused for the OpenAI-compatible
	// /images/generations endpoint; see ImageGenerationConfig.
	ImageGeneration *ImageGenerationConfig `json:"image_generation,omitempty"`

	// TextToSpeech configures the text_to_speech tool (P2-8b).
	// OFF unless the section sets "enabled": true — an absent
	// section and an absent enabled field both mean OFF (the
	// explicit toggle, owner order 2026-12-11): the tool stays
	// registered and catalogued, but every call returns a clear
	// "disabled" error and nothing is exec'd. When enabled, the
	// configured local backend synthesizes (default: Indic Tiny
	// TTS Bengali ONNX); see TextToSpeechConfig.
	TextToSpeech *TextToSpeechConfig `json:"text_to_speech,omitempty"`

	// SpeechToText configures voice-input transcription
	// (owner order 2026-12-11): Telegram voice notes and audio
	// files are transcribed by Groq Whisper (whisper-large-v3)
	// and run as turns. OFF unless the section sets
	// "enabled": true — an absent section and an absent enabled
	// field both mean OFF, exactly like text_to_speech. (The
	// owner's default-ON is a live-config choice at deploy,
	// ledgered so he can flip it; code stays opt-in so no other
	// install starts sending audio to a paid endpoint by
	// surprise.) See SpeechToTextConfig.
	SpeechToText *SpeechToTextConfig `json:"speech_to_text,omitempty"`

	// Browser configures the browser tool (P2-8c). Nil (absent —
	// the default) means the tool is OFF: it stays registered and
	// catalogued, but every call returns a clear "not configured"
	// error and no browser process is launched. When set, a local
	// headless Chromium is enabled; see BrowserConfig.
	Browser *BrowserConfig `json:"browser,omitempty"`

	// BackgroundReview configures the background-review /
	// self-improvement loop (P2-10): a model reviews a finished
	// session and PROPOSES memory/feedback/skill updates the
	// owner applies or rejects (`orion review ...`) — nothing is
	// ever applied silently. OFF unless the section sets
	// "enabled": true — an absent section and an absent enabled
	// field both mean OFF, exactly like text_to_speech: the loop
	// spends model tokens, so it is opt-in config, never a
	// surprise. See BackgroundReviewConfig.
	BackgroundReview *BackgroundReviewConfig `json:"background_review,omitempty"`

	// SideCalls routes mechanical sub-tasks (memory selector,
	// session extraction, auto-compaction and /compress
	// summarisation, background review) to a cheaper configured
	// provider/model (M-H5). Nil (absent — the default) means
	// side calls run on the main model, exactly as before: the
	// tier is opt-in config, never a surprise, and Orion never
	// routes a side call to a model the owner did not name here.
	// See SideCallConfig.
	SideCalls *SideCallConfig `json:"side_calls,omitempty"`

	// AuxVision names the vision model screenshot/ground describe
	// captures through when the main model cannot see images
	// (e.g. or-free). Nil (absent) means auto-discovery: an
	// already-configured vision route (free-pool openrouter, or a
	// keyed deepseek-flash / gpt-4o / Claude 4.5 / ollama vision
	// entry) is used; with none, captures are denied only the
	// description. See AuxVisionConfig.
	AuxVision *AuxVisionConfig `json:"aux_vision,omitempty"`

	// HybridRetrieval, when true, fuses typed-memory recall's
	// selector leg with a local BM25 keyword leg over memory
	// bodies (M-I2, internal/core/hybrid.go), protecting exact
	// names, codes and Bengali terms the header-only selector
	// can miss. Nil (absent — the default) or false means OFF:
	// recall behaves exactly as before, because the feature
	// changes which memories are injected and the owner flips
	// it deliberately (the side_calls precedent). It spends no
	// model tokens and does not raise the injected-item cap.
	HybridRetrieval *bool `json:"hybrid_retrieval,omitempty"`

	// Rooms configures multi-agent rooms (M-E7, P2-19): durable
	// CLI collaboration surfaces where configured provider/model
	// personas work under a lead/peer/router protocol with a
	// per-room token budget. OFF unless the section sets
	// "enabled": true — rooms spend model tokens across several
	// personas, so they are opt-in config, never a surprise, and
	// there is no Telegram surface. See RoomsConfig.
	Rooms *RoomsConfig `json:"rooms,omitempty"`

	// Discord configures the opt-in Discord channel (M-E1,
	// P2-13). Nil (absent — the default) or enabled=false means
	// OFF: oriond opens no Discord connection at all. Telegram
	// stays the primary channel; Discord is an additional
	// allowlisted surface on the same turn pipeline (same
	// session isolation, budget, approval gate and redaction).
	// There is deliberately still no WhatsApp/Baileys support.
	// See DiscordConfig.
	Discord *DiscordConfig `json:"discord,omitempty"`

	// fileSecrets snapshots the secrets as loaded from the config
	// file, before environment overrides are applied. envSecrets
	// records the values the environment supplied. Save restores the
	// file values for any secret that still holds its env-supplied
	// value, so an env-supplied API key or Telegram token is never
	// written to disk. A secret changed after load (e.g. by
	// `orion config set-api-key`) no longer matches its env value
	// and is persisted normally.
	fileAPIKeys    map[string]string
	fileTelegram   string
	envAPIKeys     map[string]string
	envTelegram    string
	envTelegramSet bool

	// sandboxSource records where Sandbox.Enabled came from
	// (owner option KA): an explicit sandbox.enabled in the
	// config file, the ORION_SANDBOX environment override, or
	// the bwrap-dependent default resolved at load. It drives
	// the sandbox-off warning wording, `orion sandbox status`,
	// and Save: a default- or env-derived state is never
	// cemented into the file as an explicit choice (see Save).
	// Empty means the Config was built in code, not loaded.
	sandboxSource string
	// sandboxRootSource is the same provenance for
	// Sandbox.Root: explicit file choice, ORION_SANDBOX_ROOT,
	// or the HOME-derived default. Save omits a default- or
	// env-derived root for the same reason it omits a
	// default/env enabled state — cementing the root saved
	// during a root-HOME downgrade (/root/.orion/sandbox)
	// would keep the KA default downgraded OFF forever.
	sandboxRootSource string
	// fileSandboxEnabled / fileSandboxRoot retain the underlying
	// explicit file choice (nil when the file had no such key)
	// separately from the effective Sandbox state, mirroring
	// fileAPIKeys/fileTelegram for secrets. applyEnv overwrites
	// the effective value AND its provenance, so without this
	// snapshot Save could not tell "env override over an explicit
	// choice" from "no explicit choice" and omitted the key —
	// destroying the owner's explicit enabled/root on any Save
	// under ORION_SANDBOX / ORION_SANDBOX_ROOT (KA re-review P2).
	// Save writes the retained explicit value when one exists
	// (never the env value) and omits the key only when none
	// does. SetSandboxEnabled/SetSandboxRoot update the snapshot
	// too: a fresh explicit choice replaces the file's.
	fileSandboxEnabled *bool
	fileSandboxRoot    *string

	// Debug configures the optional pprof/debug endpoint (F-A3-2).
	// Disabled by default: the daemon listens on nothing extra
	// unless the operator opts in. When enabled, the endpoint binds
	// 127.0.0.1 only — never 0.0.0.0 — and serves only the standard
	// net/http/pprof handlers (goroutine, heap, ...). It serves no
	// config, no secret, and no application data. See
	// internal/debug.
	Debug DebugConfig `json:"debug"`

	// ControlUI configures the minimal localhost control UI
	// (M-E6, P2-18). Disabled by default: the daemon listens on
	// nothing extra unless the operator opts in. When enabled it
	// binds 127.0.0.1 only, serves read-only redacted status/log
	// tail, and its one mutating action (restart, exit-42 path)
	// requires a per-boot owner token + CSRF token. The read
	// surface is unauthenticated — any local account/process can
	// read it while enabled — so take care on multi-user hosts;
	// that is why it stays off unless explicitly enabled. See
	// internal/controlui.
	ControlUI ControlUIConfig `json:"control_ui"`

	// ErrorLog configures the dedicated error log (M-F8, P3-9):
	// error/warn lines from the app logger tee'd to
	// <data_dir>/errors.log (0600, structured, redacted, rotated).
	// ON by default — absent section means enabled with default
	// bounds; opt out with {"error_log": {"disabled": true}}.
	// stderr/journald logging is unaffected either way.
	ErrorLog *ErrorLogConfig `json:"error_log,omitempty"`
}

// ErrorLogConfig is the error_log section (M-F8). MaxBytes bounds
// each file (0 = 5 MiB default) and MaxFiles the total file count
// including the current one (0 = 4 default).
type ErrorLogConfig struct {
	Disabled bool  `json:"disabled,omitempty"`
	MaxBytes int64 `json:"max_bytes,omitempty"`
	MaxFiles int   `json:"max_files,omitempty"`
}

// ErrorLogSettings is the resolved error-log configuration.
type ErrorLogSettings struct {
	Enabled  bool
	MaxBytes int64
	MaxFiles int
}

// ErrorLogSettings resolves defaults: enabled unless explicitly
// disabled, 5 MiB per file, 4 files total.
func (c *Config) ErrorLogSettings() ErrorLogSettings {
	s := ErrorLogSettings{Enabled: true, MaxBytes: 5 << 20, MaxFiles: 4}
	if c == nil || c.ErrorLog == nil {
		return s
	}
	s.Enabled = !c.ErrorLog.Disabled
	if c.ErrorLog.MaxBytes > 0 {
		s.MaxBytes = c.ErrorLog.MaxBytes
	}
	if c.ErrorLog.MaxFiles > 0 {
		s.MaxFiles = c.ErrorLog.MaxFiles
	}
	return s
}

// ImageGenerationConfig is the image_generate tool's configuration
// (P2-8a). Provider names a configured provider entry: its base
// URL and credential pool (api_key/api_keys, rotation on an
// auth/rate rejection) are reused, so no second copy of a key ever
// lives in config. Model is the image model on that endpoint and
// is required — there is no default, because a default would spend
// on a model the operator never chose. BaseURL optionally
// overrides the provider's base URL (a local OpenAI-compatible
// image endpoint, e.g. a Stable Diffusion shim, while chat keeps
// using the provider's own endpoint); with an override the key is
// optional even for a normally-keyed provider, since the override
// may be a keyless local service. OutputDir is where generated
// images are saved (empty means ~/Pictures/orion-generated); it
// must be absolute or ~-prefixed, and the tool refuses a dir the
// MEDIA denylist can never send from (~/.orion and friends).
type ImageGenerationConfig struct {
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	BaseURL   string `json:"base_url,omitempty"`
	OutputDir string `json:"output_dir,omitempty"`
}

// imageProviderDefaultBaseURLs are the shipped endpoints for the
// providers whose config default leaves base_url empty (the model
// layer fills the same defaults for chat; openai is the one that
// matters here — anthropic has no images endpoint and Validate
// rejects it). Keep in sync with internal/model's defaults.
var imageProviderDefaultBaseURLs = map[string]string{
	"openai": "https://api.openai.com/v1",
}

// ImageGenerationEndpoint resolves the image_generate endpoint
// from the config: the provider name, the effective base URL
// (image_generation.base_url override, else the provider entry's,
// else the shipped default), the image model, the provider's
// credential pool in rotation order, and the output dir ("" means
// the tool's default). enabled is false when image_generation is
// absent — the tool is off and must not make requests. Callers
// pass the result to the tool through ToolDeps; Validate has
// already rejected a half-configured section at load.
func (c *Config) ImageGenerationEndpoint() (provider, baseURL, model string, keys []string, outputDir string, enabled bool) {
	if c == nil || c.ImageGeneration == nil {
		return "", "", "", nil, "", false
	}
	ig := c.ImageGeneration
	provider = strings.ToLower(strings.TrimSpace(ig.Provider))
	entry, _ := c.providerEntry(provider)
	baseURL = strings.TrimSpace(ig.BaseURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(entry.BaseURL)
	}
	if baseURL == "" {
		baseURL = imageProviderDefaultBaseURLs[provider]
	}
	return provider, baseURL, strings.TrimSpace(ig.Model), entry.Keys(), strings.TrimSpace(ig.OutputDir), true
}

// TextToSpeechConfig is the text_to_speech tool's configuration
// (P2-8b; explicit toggle + Indic backend, owner order
// 2026-12-11).
//
// Enabled is the on/off switch: absent block = OFF, absent
// field = OFF, {"enabled": true} = on with the configured
// backend. (M-C9b's "{} = enabled" is gone — the live config
// was the only consumer and the owner wants it OFF; the
// backend/model stay configured while disabled so flipping one
// field turns it on.)
//
// Backend: "indic" (default) is Indic Tiny TTS Bengali, a
// local ONNX model (TinyTTSOnnx runtime, 24 kHz mono WAV,
// voices female/male) run by a Python interpreter with
// onnxruntime+numpy; "flite" is ffmpeg's flite filter, kept as
// the emergency fallback; "local" is the M-C9b shape (custom
// Command, or flite when no command is set). ModelDir is the
// indic-tiny-tts-bengali model directory (empty means
// ~/.orion/models/indic-tiny-tts-bengali) and Python the
// interpreter that runs it (empty means
// ~/.orion/tts-venv/bin/python); both must be absolute or
// ~-prefixed (Python may also be a bare PATH name). Voice
// names the synthesizer voice (empty means "female" for
// indic, "kal" otherwise). Command optionally overrides the
// synthesizer with an argv template — exec'd directly, never
// through a shell — with {textfile}, {output} and {voice}
// placeholders; the text is also fed on stdin (piper-style).
// {output} is required and the command must write WAV audio
// there, e.g. ["espeak-ng","-v","{voice}","-f","{textfile}",
// "-w","{output}"]. OutputDir is where WAV files are saved
// (empty means ~/Music/orion-generated); it must be absolute or
// ~-prefixed, and the tool refuses a dir the MEDIA denylist
// can never send from (~/.orion and friends).
//
// Model/runtime existence is deliberately NOT validated at
// load: a missing model must never stop the daemon starting
// (the toggle may be flipped before the model lands). The tool
// checks at call time and returns a clear unavailable error.
type TextToSpeechConfig struct {
	Enabled   bool     `json:"enabled,omitempty"`
	Backend   string   `json:"backend,omitempty"`
	Voice     string   `json:"voice,omitempty"`
	ModelDir  string   `json:"model_dir,omitempty"`
	Python    string   `json:"python,omitempty"`
	Command   []string `json:"command,omitempty"`
	OutputDir string   `json:"output_dir,omitempty"`
}

// ttsVoicePattern mirrors tools.ValidTTSVoice (config cannot
// import tools): the only voice shape that may reach the
// ffmpeg filter string or a command argv. Keep in sync.
var ttsVoicePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// TTSSettings is the resolved text_to_speech configuration:
// defaults applied, ~ expanded. Configured reports whether the
// section is present at all (config show distinguishes "not
// configured" from an explicit OFF); Enabled is the toggle.
type TTSSettings struct {
	Configured bool
	Enabled    bool
	Backend    string
	Voice      string
	ModelDir   string
	Python     string
	Command    []string
	OutputDir  string
}

// expandHomePath expands a leading ~ or ~/ to the home dir.
// Anything else is returned unchanged.
func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// TextToSpeechSettings resolves the text_to_speech settings
// from the config. Absent section: Configured and Enabled are
// both false. Present section: Enabled is the explicit toggle
// (absent field = false), Backend defaults to "indic" (or
// "local" when a custom command is set without a backend —
// the M-C9b shape), Voice defaults per backend, and
// ModelDir/Python default under ~/.orion. Validate has
// already rejected a malformed section at load.
func (c *Config) TextToSpeechSettings() TTSSettings {
	if c == nil || c.TextToSpeech == nil {
		return TTSSettings{}
	}
	tts := c.TextToSpeech
	s := TTSSettings{
		Configured: true,
		Enabled:    tts.Enabled,
		Backend:    strings.ToLower(strings.TrimSpace(tts.Backend)),
		Voice:      strings.TrimSpace(tts.Voice),
		Command:    tts.Command,
		OutputDir:  strings.TrimSpace(tts.OutputDir),
	}
	if s.Backend == "" {
		if len(s.Command) > 0 {
			s.Backend = "local"
		} else {
			s.Backend = "indic"
		}
	}
	if s.Voice == "" {
		if s.Backend == "indic" && len(s.Command) == 0 {
			s.Voice = "female"
		} else {
			s.Voice = "kal"
		}
	}
	s.ModelDir = expandHomePath(strings.TrimSpace(tts.ModelDir))
	if s.ModelDir == "" {
		s.ModelDir = expandHomePath("~/.orion/models/indic-tiny-tts-bengali")
	}
	s.Python = expandHomePath(strings.TrimSpace(tts.Python))
	if s.Python == "" {
		s.Python = expandHomePath("~/.orion/tts-venv/bin/python")
	}
	return s
}

// SpeechToTextConfig is the voice-input transcription
// configuration (owner order 2026-12-11): Groq Whisper over the
// OpenAI-compatible /audio/transcriptions endpoint.
//
// A dedicated section, not a chat provider entry: Groq is not a
// chat provider here, and naming a "custom" provider for it
// would put the key in the model picker/fallback chain where a
// chat turn could spend it. The key lives only in this section
// (config file is 0600; config show masks it) and is used only
// for transcription.
//
// Enabled is the on/off switch: absent block = OFF, absent
// field = OFF, {"enabled": true} = on. Model defaults to
// whisper-large-v3 (owner-chosen; whisper-large-v3-turbo is
// weak on noisy Bengali). BaseURL defaults to Groq's
// OpenAI-compatible endpoint; an override may point at a
// keyless local transcription service. Language defaults to
// "bn": the 2026-12-11 smoke proof showed Whisper's
// auto-detection misreading Bengali as Hindi (a Devanagari
// transcript), while "bn" produced Bengali script for the same
// Bengali-English mix. "auto" omits the language parameter so
// the endpoint detects the spoken language (Bengali, English,
// ...); an explicit code such as "bn" or "en" forces it.
type SpeechToTextConfig struct {
	Enabled  bool   `json:"enabled,omitempty"`
	APIKey   string `json:"api_key,omitempty"`
	Model    string `json:"model,omitempty"`
	BaseURL  string `json:"base_url,omitempty"`
	Language string `json:"language,omitempty"`
}

// DefaultSpeechToTextModel is the owner-chosen Whisper model.
const DefaultSpeechToTextModel = "whisper-large-v3"

// DefaultSpeechToTextBaseURL is Groq's OpenAI-compatible base.
const DefaultSpeechToTextBaseURL = "https://api.groq.com/openai/v1"

// DefaultSpeechToTextLanguage is the transcription language
// when none is configured (see SpeechToTextConfig).
const DefaultSpeechToTextLanguage = "bn"

// sttModelPattern / sttLanguagePattern bound what may reach the
// multipart form: a model id and an ISO language code (or the
// literal "auto"), never free text.
var (
	sttModelPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
	sttLanguagePattern = regexp.MustCompile(`^([a-z]{2,3}(-[A-Za-z]{2,4})?|auto)$`)
)

// STTSettings is the resolved speech_to_text configuration:
// defaults applied. Configured reports whether the section is
// present at all; Enabled is the toggle. APIKey is carried for
// the gateway's use only — it is never printed (config show
// masks it, logs never see it).
type STTSettings struct {
	Configured bool
	Enabled    bool
	APIKey     string
	Model      string
	BaseURL    string
	Language   string
}

// SpeechToTextSettings resolves the speech_to_text settings
// from the config. Absent section: Configured and Enabled are
// both false. Present section: Enabled is the explicit toggle
// (absent field = false) and Model/BaseURL/Language default as
// documented on SpeechToTextConfig. Validate has already
// rejected a malformed section at load.
func (c *Config) SpeechToTextSettings() STTSettings {
	if c == nil || c.SpeechToText == nil {
		return STTSettings{}
	}
	stt := c.SpeechToText
	s := STTSettings{
		Configured: true,
		Enabled:    stt.Enabled,
		APIKey:     strings.TrimSpace(stt.APIKey),
		Model:      strings.TrimSpace(stt.Model),
		BaseURL:    strings.TrimRight(strings.TrimSpace(stt.BaseURL), "/"),
		Language:   strings.ToLower(strings.TrimSpace(stt.Language)),
	}
	if s.Model == "" {
		s.Model = DefaultSpeechToTextModel
	}
	if s.BaseURL == "" {
		s.BaseURL = DefaultSpeechToTextBaseURL
	}
	if s.Language == "" {
		s.Language = DefaultSpeechToTextLanguage
	}
	return s
}

// BrowserConfig is the browser tool's configuration (P2-8c). An
// empty section ("browser": {}) is a complete opt-in: a
// Chromium-family binary auto-discovered in PATH, launched
// headless with a throwaway profile per call. Binary optionally
// names the browser executable (a PATH name, or an absolute or
// ~-prefixed path; never a shell string — it is exec'd directly
// with tool-built argv). NoSandbox adds --no-sandbox for hosts
// where Chromium's sandbox cannot start; it weakens renderer
// isolation, so it defaults off and is never retried silently.
type BrowserConfig struct {
	// Enabled optionally disables the one-shot headless tool
	// while keeping the session opt-in below (session-only
	// operation). Nil = headless enabled by section presence,
	// the original semantics; explicit false = headless off.
	Enabled   *bool  `json:"enabled,omitempty"`
	Binary    string `json:"binary,omitempty"`
	NoSandbox bool   `json:"no_sandbox,omitempty"`
	// Session opts in to existing-session control (the operator's
	// already-running, logged-in Firefox). Nil/disabled = off,
	// even when the headless tool above is enabled.
	Session *BrowserSessionConfig `json:"session,omitempty"`
}

// BrowserSessionConfig is the existing-session opt-in: Firefox via
// WebDriver BiDi, loopback-only. Port 0 means the 9222 default.
// There is no Chromium CDP session path and no engine selection.
type BrowserSessionConfig struct {
	Enabled         bool `json:"enabled,omitempty"`
	FirefoxBiDiPort int  `json:"firefox_bidi_port,omitempty"`
}

// BrowserSettings resolves the browser settings from the config:
// the binary ("" means auto-discover), the no-sandbox opt-in, and
// whether the tool is enabled at all. enabled is false when
// browser is absent — the tool is off and must not launch
// anything. Validate has already rejected a malformed section at
// load.
func (c *Config) BrowserSettings() (binary string, noSandbox bool, enabled bool) {
	if c == nil || c.Browser == nil {
		return "", false, false
	}
	if c.Browser.Enabled != nil && !*c.Browser.Enabled {
		return strings.TrimSpace(c.Browser.Binary), c.Browser.NoSandbox, false
	}
	return strings.TrimSpace(c.Browser.Binary), c.Browser.NoSandbox, true
}

// BrowserSessionSettings resolves the existing-session opt-in.
// enabled is false unless browser.session.enabled is true; the
// port is returned as configured (0 = the tool's 9222 default).
func (c *Config) BrowserSessionSettings() (enabled bool, bidiPort int) {
	if c == nil || c.Browser == nil || c.Browser.Session == nil || !c.Browser.Session.Enabled {
		return false, 0
	}
	return true, c.Browser.Session.FirefoxBiDiPort
}

// BackgroundReviewConfig is the background-review loop's
// configuration (P2-10; see internal/review).
//
// Enabled is the on/off switch: absent block = OFF, absent field
// = OFF, {"enabled": true} = on. TokenBudget is the HARD
// per-review cap — estimated prompt tokens + max_tokens never
// exceed it, enforced before the model call is made (0 means the
// 4000 default; valid range when set is 500-100000). MinTurns is
// the minimum number of user turns before a session is reviewable
// at all (0 means the 3 default; valid range when set is 1-100).
// Even when enabled, a deterministic signal pre-filter skips the
// model call entirely for sessions with nothing durable in them,
// and proposals are never applied without the owner's explicit
// `orion review apply`. Enabled also wires the deterministic
// mistake ledger (M-D4, internal/review mistakes.go): repeated
// drift/extraction-gate findings across distinct sessions become
// pending feedback proposals with no model call at all.
type BackgroundReviewConfig struct {
	Enabled     bool `json:"enabled,omitempty"`
	TokenBudget int  `json:"token_budget,omitempty"`
	MinTurns    int  `json:"min_turns,omitempty"`
}

// Background-review defaults. They mirror internal/review's
// DefaultTokenBudget/DefaultMinTurns (config cannot import review
// without inverting the layering); keep in sync.
const (
	DefaultBackgroundReviewTokenBudget = 4000
	DefaultBackgroundReviewMinTurns    = 3
)

// BackgroundReviewSettings is the resolved background_review
// configuration: defaults applied. Configured reports whether the
// section is present at all (config show distinguishes "not
// configured" from an explicit OFF); Enabled is the toggle.
type BackgroundReviewSettings struct {
	Configured  bool
	Enabled     bool
	TokenBudget int
	MinTurns    int
}

// BackgroundReviewSettings resolves the background_review
// settings from the config. Absent section: Configured and
// Enabled are both false, defaults still reported so config show
// can name what enabling would use. Validate has already rejected
// a malformed section at load.
func (c *Config) BackgroundReviewSettings() BackgroundReviewSettings {
	s := BackgroundReviewSettings{
		TokenBudget: DefaultBackgroundReviewTokenBudget,
		MinTurns:    DefaultBackgroundReviewMinTurns,
	}
	if c == nil || c.BackgroundReview == nil {
		return s
	}
	s.Configured = true
	s.Enabled = c.BackgroundReview.Enabled
	if c.BackgroundReview.TokenBudget > 0 {
		s.TokenBudget = c.BackgroundReview.TokenBudget
	}
	if c.BackgroundReview.MinTurns > 0 {
		s.MinTurns = c.BackgroundReview.MinTurns
	}
	return s
}

// SideCallTasks is the closed set of mechanical sub-tasks that
// may route to the side-call tier (M-H5). There is deliberately
// no "classification" task: Orion has no model-based classifier
// side call today (drift and review signal detection are
// deterministic), so naming one would route nothing.
var SideCallTasks = []string{"selector", "extraction", "compaction", "compress", "review"}

// SideCallConfig is the side-call routing tier (M-H5).
//
// Provider names a configured provider entry (required when the
// section is present); Model is the exact model id for that
// provider (empty means the entry's configured model, else the
// top-level model — the ResolveProviderModel rule). Naming a
// model different from the entry's configured model is a pin:
// it bypasses that entry's free_pool for side calls only, while
// naming the configured model (or omitting Model) reuses the
// entry exactly as configured, free pool included. Tasks limits
// routing to the named sub-tasks (empty = all of SideCallTasks);
// an unlisted task stays on the main model. Escalate (default
// true) retries a failed or low-confidence cheap-tier result
// ONCE on the main model; false makes the cheap result final
// (its failure is the task's failure, handled as today).
// Unknown keys inside the section are rejected at load
// (UnmarshalJSON): a typo'd "task"/"escalat" silently ignored
// would route every task with escalation on while the owner
// believes otherwise. The rest of the config keeps ignoring
// unknown keys (forward compatibility); this section is
// small, closed, and spend-bearing, so it is strict.
type SideCallConfig struct {
	Provider string   `json:"provider,omitempty"`
	Model    string   `json:"model,omitempty"`
	Tasks    []string `json:"tasks,omitempty"`
	Escalate *bool    `json:"escalate,omitempty"`
}

// UnmarshalJSON decodes the side_calls section strictly:
// unknown fields are a load error naming the field.
func (c *SideCallConfig) UnmarshalJSON(data []byte) error {
	type alias SideCallConfig // alias drops this method: no recursion
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var v alias
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("config: side_calls: %w", err)
	}
	*c = SideCallConfig(v)
	return nil
}

// SideCallSettings is the resolved side_calls configuration:
// defaults applied (all tasks, escalation on). Configured
// reports whether the section is present at all.
type SideCallSettings struct {
	Configured bool
	Provider   string
	Model      string
	Tasks      []string
	Escalate   bool
}

// SideCallSettings resolves the side_calls settings. Absent
// section: Configured false and no routing anywhere. Validate
// has already rejected a malformed section at load.
func (c *Config) SideCallSettings() SideCallSettings {
	s := SideCallSettings{Escalate: true}
	if c == nil || c.SideCalls == nil {
		return s
	}
	s.Configured = true
	s.Provider = strings.ToLower(strings.TrimSpace(c.SideCalls.Provider))
	s.Model = strings.TrimSpace(c.SideCalls.Model)
	if len(c.SideCalls.Tasks) == 0 {
		s.Tasks = append([]string(nil), SideCallTasks...)
	} else {
		for _, task := range c.SideCalls.Tasks {
			s.Tasks = append(s.Tasks, strings.ToLower(strings.TrimSpace(task)))
		}
	}
	if c.SideCalls.Escalate != nil {
		s.Escalate = *c.SideCalls.Escalate
	}
	return s
}

// AuxVisionConfig is the aux-vision route: Provider names a
// configured provider entry, Model the vision model on it (empty
// = entry's configured model). The named model MUST support image
// input — Orion trusts the owner's explicit naming for providers
// whose vision models it cannot enumerate (openrouter/custom
// vision ids); a text-only model here fails at describe time and
// the failure is reported, never faked. Unknown keys are
// rejected at load (spend-bearing section, side_calls rule).
type AuxVisionConfig struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// UnmarshalJSON decodes aux_vision strictly.
func (c *AuxVisionConfig) UnmarshalJSON(data []byte) error {
	type alias AuxVisionConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var v alias
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("config: aux_vision: %w", err)
	}
	*c = AuxVisionConfig(v)
	return nil
}

// AuxVisionSettings resolves aux_vision. Configured=false means
// auto-discovery (app layer).
func (c *Config) AuxVisionSettings() (provider, model string, configured bool) {
	if c == nil || c.AuxVision == nil {
		return "", "", false
	}
	return strings.ToLower(strings.TrimSpace(c.AuxVision.Provider)), strings.TrimSpace(c.AuxVision.Model), true
}

// HybridRetrievalEnabled reports whether M-I2 hybrid retrieval
// (BM25 keyword leg fused with the memory selector) is opted
// in. Absent key = OFF, exactly the pre-M-I2 recall path.
func (c *Config) HybridRetrievalEnabled() bool {
	return c != nil && c.HybridRetrieval != nil && *c.HybridRetrieval
}

// RoomsConfig is the multi-agent rooms configuration (M-E7; see
// internal/room). Enabled is the on/off switch: absent block =
// OFF, absent field = OFF, {"enabled": true} = on. Room definitions
// themselves (members, budgets) live in the room store under
// <data_dir>/rooms, created via `orion room create` — config only
// gates the feature.
type RoomsConfig struct {
	Enabled bool `json:"enabled,omitempty"`
}

// RoomsEnabled reports whether multi-agent rooms are opted in.
func (c *Config) RoomsEnabled() bool {
	return c != nil && c.Rooms != nil && c.Rooms.Enabled
}

// DiscordConfig is the Discord channel configuration (M-E1,
// P2-13).
//
// Enabled is the on/off switch: absent block = OFF, absent field
// = OFF, {"enabled": true} = on. Enabling requires Token and a
// non-empty AllowedUserIDs — Validate refuses both omissions at
// load, so an enabled-but-open Discord can never start (the
// telegram_allowed_chats rule, one channel over). The token lives
// only in this section (config file is 0600; config show masks
// it, logs never see it) and there is no environment override:
// one home for the secret, nothing for Save to leak back to disk.
//
// AllowedUserIDs / AllowedChannelIDs are Discord snowflakes as
// STRINGS (JSON numbers lose integer precision above 2^53, and
// snowflakes are ~2^60). AllowedUserIDs is the fail-closed
// boundary: only these users may drive the agent, in DMs and in
// guild channels (guild messages additionally require an
// @mention of the bot). AllowedChannelIDs, when non-empty,
// further restricts which channels (DM or guild) are answered;
// empty means any channel an allowlisted user speaks in. Bot
// authors and the bot itself are always ignored.
type DiscordConfig struct {
	Enabled           bool     `json:"enabled,omitempty"`
	Token             string   `json:"token,omitempty"`
	AllowedUserIDs    []string `json:"allowed_user_ids,omitempty"`
	AllowedChannelIDs []string `json:"allowed_channel_ids,omitempty"`
}

// discordSnowflakePattern bounds a Discord id: decimal digits
// only. Real snowflakes are 17-20 digits today; the lower bound
// stays loose so a future shorter id is a config edit, not a code
// change, while names ("general") and pasted mentions are still
// rejected at load with the field named.
var discordSnowflakePattern = regexp.MustCompile(`^[0-9]{5,20}$`)

// DiscordSettings is the resolved discord configuration:
// Configured reports whether the section is present at all
// (config show distinguishes "not configured" from an explicit
// OFF); Enabled is the toggle. Token is carried for the
// gateway's use only — it is never printed.
type DiscordSettings struct {
	Configured        bool
	Enabled           bool
	Token             string
	AllowedUserIDs    []string
	AllowedChannelIDs []string
}

// DiscordSettings resolves the discord settings from the config.
// Absent section: Configured and Enabled are both false. Present
// section: Enabled is the explicit toggle (absent field = false)
// and the allowlists are trimmed and de-duplicated. Validate has
// already rejected a malformed section at load.
func (c *Config) DiscordSettings() DiscordSettings {
	if c == nil || c.Discord == nil {
		return DiscordSettings{}
	}
	d := c.Discord
	return DiscordSettings{
		Configured:        true,
		Enabled:           d.Enabled,
		Token:             strings.TrimSpace(d.Token),
		AllowedUserIDs:    dedupeStrings(d.AllowedUserIDs),
		AllowedChannelIDs: dedupeStrings(d.AllowedChannelIDs),
	}
}

// dedupeStrings trims, drops empties and de-duplicates, keeping
// first-seen order.
func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// DebugConfig is the debug/pprof endpoint configuration (see
// Config.Debug). PprofEnabled opts in; PprofPort is the TCP port
// (0 means the 6060 default — see Config.DebugPprofPort).
type DebugConfig struct {
	PprofEnabled bool `json:"pprof_enabled"`
	PprofPort    int  `json:"pprof_port"`
}

// ControlUIConfig is the localhost control UI configuration (see
// Config.ControlUI). Enabled opts in; Port is the TCP port on
// 127.0.0.1 (0 means the 8787 default — see Config.ControlUIPort).
type ControlUIConfig struct {
	Enabled bool `json:"enabled"`
	Port    int  `json:"port"`
}

// MediaDeliveryConfig configures Telegram file delivery (MEDIA: tags
// in the agent's reply; see internal/messaging).
//
// Enabled turns extraction on (default true). AllowDirs lists the
// directories files may be sent from; empty means no restriction —
// files may be sent from anywhere except the denylist. An
// explicitly set list restricts delivery to those directories.
// (default 5); MaxBytes caps one file's size (default 50 MiB, the
// Bot API limit). Out-of-range limits are clamped by Resolve,
// never rejected: a config file that sets an absurd value gets the
// nearest sane one.
type MediaDeliveryConfig struct {
	Enabled   bool     `json:"enabled"`
	AllowDirs []string `json:"media_allow_dirs"`
	MaxFiles  int      `json:"media_max_files"`
	MaxBytes  int64    `json:"media_max_bytes"`
}

// DefaultMediaMaxFiles is the default (and the value a zero
// MaxFiles resolves to): at most 5 files per reply.
const DefaultMediaMaxFiles = 5

// MaxMediaFiles is the hard cap on files per reply: a larger
// configured value is clamped down to this.
const MaxMediaFiles = 20

// DefaultMediaMaxBytes is the default per-file size cap: 50 MiB,
// the Bot API limit for bot file uploads.
const DefaultMediaMaxBytes = 50 << 20

// DefaultMediaDeliveryConfig returns the media-delivery defaults:
// enabled, 5 files per reply, 50 MiB per file, default allowlist
// dirs (AllowDirs empty means the defaults in internal/messaging).
func DefaultMediaDeliveryConfig() MediaDeliveryConfig {
	return MediaDeliveryConfig{
		Enabled:  true,
		MaxFiles: DefaultMediaMaxFiles,
		MaxBytes: DefaultMediaMaxBytes,
	}
}

// Resolve returns mc with defaults filled in and out-of-range limits
// clamped. It never rejects: MaxFiles <= 0 becomes the default (5),
// above 20 becomes 20; MaxBytes <= 0 becomes the default (50 MiB),
// above 50 MiB becomes 50 MiB. Enabled and AllowDirs pass through
// unchanged — a zero MediaDeliveryConfig stays disabled, so a
// gateway built without the option never extracts tags.
func (mc MediaDeliveryConfig) Resolve() MediaDeliveryConfig {
	if mc.MaxFiles <= 0 {
		mc.MaxFiles = DefaultMediaMaxFiles
	} else if mc.MaxFiles > MaxMediaFiles {
		mc.MaxFiles = MaxMediaFiles
	}
	if mc.MaxBytes <= 0 {
		mc.MaxBytes = DefaultMediaMaxBytes
	} else if mc.MaxBytes > DefaultMediaMaxBytes {
		mc.MaxBytes = DefaultMediaMaxBytes
	}
	return mc
}

// defaultConfig builds the default configuration with the given data
// directory (which may be empty when no home directory is known; see
// Default).
func defaultConfig(dataDir string) *Config {
	cfg := &Config{
		DefaultProvider: "ollama",
		Providers: map[string]ProviderConfig{
			"openai":     {Name: "openai", Model: "gpt-4o-mini"},
			"deepseek":   {Name: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-flash"},
			"anthropic":  {Name: "anthropic", Model: "claude-sonnet-4-5"},
			"ollama":     {Name: "ollama", BaseURL: "http://localhost:11434", Model: "llama3.1"},
			"openrouter": {Name: "openrouter", BaseURL: "https://openrouter.ai/api/v1", Model: "deepseek/deepseek-chat"},
			"or-free":    {Name: "or-free", BaseURL: "http://127.0.0.1:8791/v1", Model: "or-free"},
		},
		Model:   "",
		DataDir: dataDir,
		// MaxSteps 40 (was 20): a computer-use grounding loop
		// needs 15-25 steps on a medium task (plan §4.7-2);
		// matches core.defaultMaxSteps.
		MaxSteps:           40,
		TimeoutSeconds:     120,
		MaxToolResultBytes: DefaultMaxToolResultBytes,
		MaxHistoryTokens:   0, // auto: half the provider's window
		// P2-O5/P2-O9 defaults: a 10-minute allow-all window and an
		// unlimited (0) per-chat daily budget (owner order
		// 2026-12-11; a finite cap is opt-in).
		AllowAllTelegramChatsWindowMinutes: DefaultAllowAllTelegramWindowMinutes,
		PerChatDailyTokenBudget:            DefaultPerChatDailyTokenBudget,
	}
	// Sandbox starts from the bare sandbox.DefaultConfig (off,
	// rooted at <dataDir>/sandbox); DefaultE/Load then resolve
	// the KA default over it (on when bwrap is available,
	// warn-and-run off when it is missing — see
	// resolveSandboxDefault). The
	// bare default stays off so code that confines by its own
	// policy (code_exec, MCP) keeps setting Enabled explicitly.
	cfg.Sandbox = sandbox.DefaultConfig(dataDir)
	cfg.sandboxRootSource = sandboxRootDefault
	// Media delivery defaults ON (enabled, 5 files, 50 MiB): the
	// agent may send files with MEDIA: tags. Only an explicit
	// media.enabled=false in the config file opts out — Load
	// unmarshals over these defaults, so an omitted "media" key
	// keeps them.
	cfg.Media = DefaultMediaDeliveryConfig()
	return cfg
}

// DefaultE returns a safe, local-first configuration. It fails with a
// clear error when the home directory cannot be determined, instead of
// silently falling back to a relative ".orion" data directory (which
// would put config and memory in whatever the working directory
// happens to be). Prefer DefaultE (and Load, which uses it) over
// Default whenever an error can be returned.
func DefaultE() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("config: cannot determine home directory: %w", err)
	}
	cfg := defaultConfig(filepath.Join(home, ".orion"))
	cfg.resolveSandboxDefault()
	return cfg, nil
}

// Sandbox source values: where Sandbox.Enabled came from. These
// strings are operator-facing (`orion sandbox status`,
// `orion config show`), so they say the source in plain words.
const (
	sandboxSourceExplicit            = "explicit (sandbox.enabled in config file)"
	sandboxSourceEnv                 = "environment (ORION_SANDBOX)"
	sandboxSourceDefaultBwrap        = "default (bwrap available)"
	sandboxSourceDefaultNoBwrap      = "default (bwrap unavailable)"
	sandboxSourceDefaultRootUnusable = "default (sandbox root unusable)"
)

// bwrapAvailable is the probe config load consults to resolve the
// KA sandbox default. It is a variable so tests can drive the
// bwrap-available / bwrap-missing branches without depending on
// the runner's bubblewrap; production code never reassigns it.
var bwrapAvailable = sandbox.BwrapAvailable

// resolveSandboxDefault applies the KA default to a freshly built
// default config: sandbox ON when bwrap is available on this
// host, OFF (warn-and-run — the loud SandboxDisabledWarning names
// bwrap) when bwrap is missing. Load calls this via DefaultE before the
// file and environment override it, so an explicit
// sandbox.enabled (on or off) and ORION_SANDBOX always win.
func (c *Config) resolveSandboxDefault() {
	if bwrapAvailable() {
		c.Sandbox.Enabled = true
		c.sandboxSource = sandboxSourceDefaultBwrap
		c.downgradeSandboxDefaultIfRootUnusable()
	} else {
		c.Sandbox.Enabled = false
		c.sandboxSource = sandboxSourceDefaultNoBwrap
	}
}

// downgradeSandboxDefaultIfRootUnusable keeps the KA default from
// breaking startup (audit step 1) or confining to an unsafe root:
// when the sandbox is on only by default and the effective root
// is an absolute path in a place the sandbox must never occupy
// (a system tree, e.g. the HOME-derived /root/.orion/sandbox
// under a root HOME), the default downgrades to OFF and the loud
// warning names the root. An explicitly enabled sandbox with the
// same root still fails Validate at load, and a relative root
// still fails the cheap form check — only the default's own
// placement problem warn-and-runs.
func (c *Config) downgradeSandboxDefaultIfRootUnusable() {
	if !c.Sandbox.Enabled || c.sandboxSource != sandboxSourceDefaultBwrap {
		return
	}
	eff := c.Sandbox.Resolve(c.DataDir)
	if root := strings.TrimSpace(eff.Root); root == "" || !filepath.IsAbs(root) {
		return
	}
	if err := eff.Validate(); err != nil {
		c.Sandbox.Enabled = false
		c.sandboxSource = sandboxSourceDefaultRootUnusable
	}
}

// SandboxSource reports where Sandbox.Enabled came from: an
// explicit sandbox.enabled in the config file, the ORION_SANDBOX
// environment override, or the KA bwrap-dependent default.
func (c *Config) SandboxSource() string {
	if c.sandboxSource == "" {
		return "unset (no config loaded)"
	}
	return c.sandboxSource
}

// SetSandboxEnabled records an explicit operator choice (the
// `orion sandbox on|off` toggle): Save persists it as
// sandbox.enabled in the file, where it wins over the KA default
// on every later load. Setting Sandbox.Enabled directly after a
// Load does not mark the choice explicit — a default- or
// env-derived state is deliberately not cemented by Save.
func (c *Config) SetSandboxEnabled(on bool) {
	c.Sandbox.Enabled = on
	c.sandboxSource = sandboxSourceExplicit
	c.fileSandboxEnabled = &on
}

// Sandbox root provenance values (internal; SandboxSource is the
// operator-facing enabled-state source).
const (
	sandboxRootExplicit = "explicit"
	sandboxRootEnv      = "environment"
	sandboxRootDefault  = "default"
)

// SetSandboxRoot records an explicit operator root choice: Save
// persists it as sandbox.root, where it is respected on every
// later load. Setting Sandbox.Root directly after a Load does
// not mark the choice explicit — a default- or env-derived root
// is deliberately not cemented by Save.
func (c *Config) SetSandboxRoot(root string) {
	c.Sandbox.Root = root
	c.sandboxRootSource = sandboxRootExplicit
	c.fileSandboxRoot = &root
}

// Default returns a safe, local-first configuration. It cannot return
// an error, so when the home directory cannot be determined it returns
// the defaults with an empty DataDir: Validate then rejects the config
// ("data_dir must not be empty") instead of the config silently
// pointing at a relative ".orion" directory. Callers that can handle
// an error should use DefaultE or Load, which surface the home-directory
// error at the source.
func Default() *Config {
	cfg, err := DefaultE()
	if err != nil {
		return defaultConfig("")
	}
	return cfg
}

// AllowAllWindow returns the effective allow-all opt-in window
// (P2-O5): the configured minutes, or the 10-minute default when the
// field is unset (0). The gateway measures the window from its own
// creation (daemon start); see messaging.WithAllowAll.
func (c *Config) AllowAllWindow() time.Duration {
	mins := c.AllowAllTelegramChatsWindowMinutes
	if mins <= 0 {
		mins = DefaultAllowAllTelegramWindowMinutes
	}
	return time.Duration(mins) * time.Minute
}

// AllowAllTelegramWarning returns the LOUD startup warning for the
// allow-all opt-in (P2-O5): it names the risk, the auto-disable
// window, and the fix (set telegram_allowed_chats). It returns ""
// when the opt-in is off, so callers can print it unconditionally.
// The daemon startup paths print this to stderr whenever it is
// non-empty — an operator who enables allow-all must not be able to
// miss that the bot is open to every Telegram chat, even briefly.
func (c *Config) AllowAllTelegramWarning() string {
	if !c.AllowAllTelegramChats {
		return ""
	}
	return fmt.Sprintf("WARNING: allow_all_telegram_chats is ON — ANY Telegram chat can drive this agent (including shell_exec) until the opt-in auto-disables %s after the window first opened. This is for first-time setup only (send /whoami to learn your chat ID): set telegram_allowed_chats in config.json and restart, and never leave allow_all_telegram_chats=true in a running deployment.",
		c.AllowAllWindow())
}

// SandboxDisabledWarning returns the LOUD startup warning for
// the sandbox-off state (F-A23W2-16): with the sandbox off, the
// shell denylist's documented bypass classes are uncontained —
// the denylist cannot see them, and nothing else contains them.
// It returns "" when the sandbox is enabled, so callers can print
// it unconditionally. The daemon startup paths print this to
// stderr whenever it is non-empty — an operator running without
// the sandbox must not be able to miss that shell_exec can read
// the agent's own config and keys, or WHY it is off (bwrap
// missing, explicit off, env off, unusable default root — the
// prefix names the source and the fix). The warning is a
// warning, not a Validate error: warn-and-run is the KA default
// when bwrap is missing, so startup must stay possible while the
// loss of containment stays loud.
func (c *Config) SandboxDisabledWarning() string {
	if c.Sandbox.Enabled {
		return ""
	}
	return c.sandboxOffWarningPrefix() + " — shell_exec runs unconfined, and the shell denylist's documented bypass classes are now UNCONTAINED: (1) an operand whose variable cannot be resolved statically (cat $X/.orion/config.json with $X unassigned, including a relative operand after cd $X/popd); (2) a path built by string concatenation inside an interpreter; (3) a file read through an already-open file descriptor (cat <&3). Symlink aliases are resolved by the denylist (M-F3, including glued input redirection, glob/brace components, cd-relative and $PWD/$OLDPWD targets, parameter-expansion operator forms (${PWD:-/tmp}/..., checked on both branches), statically-known assignment capture (for-loop list values, set --/shift/function-call positional parameters, conditional/subshell and if/else/case branch reassignment unioned, getopts OPTARG, function-call and special-builtin assignment prefixes, word-splitting at the use site and into positional parameters (empty fields from non-whitespace IFS delimiters and explicit tab/newline IFS, eval-assigned included), \"$*\"/\"$@\" join capture with empty fields preserved, statically-known eval assignments (including eval code held in a variable, positional parameter or array element with quoted whitespace preserved through every capture channel, eval -- included), function bodies re-checked at call time (including definitions inside if/elif/for/while/until bodies and bash time f() definitions unioned with any prior definition, conditional unset -f, and unset carrying both -f and -v keeping the function), trap/background/coproc deferred code, bash nameref (declare -n) aliasing including deep chains, heredoc read capture, printf -v format suffixes, array assignment including explicit indices, static echo/printf/pwd/eval command-substitution producer output with whitespace preserved in append/concat assignments (glued backtick/quoted producer concatenation, multi-argument printf -v including its -- terminator, the glued printf -vx and array-element printf -v x[1] targets and multi-argument eval-code building, and other arguments after a producer, single unquoted backtick array element split, whole-array copy (b=(\"${a[@]}\")) preserving elements and indices, whole-array slice/substitution (${a[@]:1}, ${a[@]/tmp/etc}) preserving the element sequence, scalar whole-array join (b=\"${a[*]}\") captured at assignment time, eval code copied through another variable, array element, positional parameter or for-loop variable, whole-array join through read/mapfile/a producer (read b <<< \"${a[*]}\", b=$(echo \"${a[*]}\")), an IFS=/ join separator preserved through trim/substring and ##* trim uses, eval code through an operator-word/indirect/substring-length copy (e=\"${u:-$c}\", n=c; e=\"${!n}\", positional/special left-hand side and indirect-through-element/positional forms included: e=\"${1:-$c}\", e=\"${@:-$c}\", d=(c); e=\"${!d[0]}\", f(){ echo \"${!1}\"; }; e=$(f c), subscript-expression element d=(x c); i=1; e=\"${!d[i]}\", indirect assign n=u; e=\"${!n:=$c}\" assigns through the indirect name, substring-length tail ${!d[0]:0:${#c}}, empty-array keys default d=(); e=\"${!d[@]:-$c}\", nameref-to-array/element declare -n r=d; e=\"${r[0]}\", prefix/postfix subscript inc/dec and compound-assign (+=, &=, |=, ...) side effects recorded in a subscript, slice, $((...)), ((...)) or let (d=(x c); i=0; e=\"${!d[++i]}\", ((i+=1)); f=\"${!d[i]}\", trap-action copy trap 'f=\"${!d[++i]}\"' DEBUG; eval \"$f\", a parenthesized compound assign if (( (i-=1)<9 )), a plain-element copy with a side-effect subscript e=\"${d[++i]}\"; eval \"${!e}\", a slice side effect in an array element a=(\"${v:i++:1}\"), a trap action held in a variable, array element, printf -v/read/mapfile value or positional, or copying in two steps, old-style $[i&=1], a newline (or CRLF/line continuation) inside ((...))/$((...))/$[...] treated as whitespace, an empty-init for-header for ((; i<2; i+=1)) with empty clauses in any position, space/tab before ] in old-style $[i+=1 ], and trap code-string shapes beyond the quoted assignment (unquoted f=${!d[++i]}, leading-space, :; f=..., declare/export f=..., eval \"${!d[++i]}\", printf format-built printf -v t 'f=\"%s\"' '${!d[++i]}' and explicit-index element a=([0]='f=...')) through those channels), nameref assign side effect through a subscript too (declare -n r=u; e=\"${r:=$c}\"; eval \"$u\", e=\"${r[0]:=$c}\") and non-EXIT trap assignment/eval propagation (trap 'x=$HOME' DEBUG; cat $x/..., EXIT traps do not propagate) included), an IFS=-prefixed read and a function producer (f(){ echo \"$c\"; }; e=$(f)), leading-whitespace glued code, direct-eval quoted-first glued code and backtick-append eval-code building with the quote split across appends, herestring read and array-append forms included), $(pwd); commands past 64 KiB or with substitution nesting past 16 levels refused fail-closed) and in-command ln -s), except a symlink swapped between check and exec (TOCTOU). The denylist cannot see the three classes above, and with the sandbox off nothing else stops them — a shell command can read ~/.orion/config.json (Telegram token, API keys), ~/.ssh, and ~/.gnupg. Network/script (egress/script) forms are detected heuristically and fresh-approved with their destination/script named, but that detection is heuristic friction + disclosure, not containment: with the sandbox off an approved or undetected command reaches the host network and filesystem, and only the absolute-refusal set (metadata/loopback destinations) is refused outright. Enable the sandbox (sandbox.enabled=true or ORION_SANDBOX=on) to confine shell_exec. See \"Sandbox (shell_exec)\" in README.md and SECURITY.md."
}

// sandboxOffWarningPrefix names why the sandbox is off and how to
// turn it on, per source. The full warning appends the uncontained
// bypass classes; SandboxWarningLine is the one-line form.
func (c *Config) sandboxOffWarningPrefix() string {
	switch c.sandboxSource {
	case sandboxSourceDefaultNoBwrap:
		return "WARNING: sandbox is OFF (bwrap unavailable on this host — install bubblewrap for the default-on sandbox, or enable it explicitly with `orion sandbox on`, sandbox.enabled=true, or ORION_SANDBOX=on)"
	case sandboxSourceDefaultRootUnusable:
		return fmt.Sprintf("WARNING: sandbox is OFF (the default sandbox root %q is unusable — inside a system tree; set sandbox.root to a safe absolute path, then run `orion sandbox on`)", c.Sandbox.Resolve(c.DataDir).Root)
	case sandboxSourceExplicit:
		return "WARNING: sandbox is OFF (explicitly disabled with sandbox.enabled=false; re-enable with `orion sandbox on`)"
	case sandboxSourceEnv:
		return "WARNING: sandbox is OFF (ORION_SANDBOX=off in the environment; unset it or set ORION_SANDBOX=on)"
	default:
		return "WARNING: sandbox is OFF (enable it with `orion sandbox on`, sandbox.enabled=true, or ORION_SANDBOX=on)"
	}
}

// SandboxWarningLine is the one-line sandbox-off warning for
// operator surfaces that list state (`orion config show`,
// `orion sandbox status` — external audit F-02 residue: config
// show printed the flag and probe but no warning, so an operator
// could read sandbox_enabled: false without seeing that
// shell_exec is unconfined). It returns "" when the sandbox is
// enabled. The startup paths keep the full SandboxDisabledWarning.
func (c *Config) SandboxWarningLine() string {
	if c.Sandbox.Enabled {
		return ""
	}
	return c.sandboxOffWarningPrefix() + " — shell_exec runs unconfined and the denylist's documented bypass classes are UNCONTAINED; egress/script detection is heuristic friction + disclosure, not containment (see SECURITY.md)."
}

// DebugPprofPort returns the effective pprof port (F-A3-2): the
// configured port, or debug.DefaultPprofPort (6060) when the field
// is unset (0).
func (c *Config) DebugPprofPort() int {
	if c.Debug.PprofPort == 0 {
		return debug.DefaultPprofPort
	}
	return c.Debug.PprofPort
}

// ControlUIPort returns the effective control UI port (M-E6): the
// configured port, or controlui.DefaultPort (8787) when unset (0).
func (c *Config) ControlUIPort() int {
	if c.ControlUI.Port == 0 {
		return controlui.DefaultPort
	}
	return c.ControlUI.Port
}

// DefaultPath returns the default config file path
// (~/.orion/config.json). It fails with a clear error when the home
// directory cannot be determined, instead of building a relative path
// that would read or write config.json in the working directory.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config: cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".orion", "config.json"), nil
}

// Validate checks the config is usable. It rejects every
// misconfiguration that would otherwise fail later, at runtime, with a
// confusing error: bad numeric bounds, a bad or missing data dir, an
// unknown provider, a provider entry that disagrees with its key, a
// bad base URL, a default provider with no model, a key-requiring
// provider with no API key, and a malformed Telegram token. Only the
// default (active) provider is checked for a model and an API key: the
// other entries are spares and may legitimately be key-less until used.
func (c *Config) Validate() error {
	if _, err := accessmode.Parse(string(c.AccessMode)); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// M-F8: error-log bounds — 0 means default; absurd values are
	// typos (a 10-byte file rotates every line, a 1 TiB cap defeats
	// rotation), rejected rather than clamped like the caps below.
	if c.ErrorLog != nil {
		if mb := c.ErrorLog.MaxBytes; mb != 0 && (mb < 4096 || mb > 64<<20) {
			return fmt.Errorf("config: error_log.max_bytes must be 0 (default) or between 4096 and %d", 64<<20)
		}
		if mf := c.ErrorLog.MaxFiles; mf != 0 && (mf < 1 || mf > 16) {
			return errors.New("config: error_log.max_files must be 0 (default) or between 1 and 16")
		}
	}
	if c.MaxSteps < 1 || c.MaxSteps > 200 {
		return errors.New("config: max_steps must be between 1 and 200")
	}
	// M-H7: 0 means the default soft budget, negative means off
	// (fix round 1, F4); only an absurd positive value is a typo,
	// rejected like the caps around it.
	if c.SoftStepBudget > 200 {
		return errors.New("config: soft_step_budget must be negative (off), 0 (default), or between 1 and 200")
	}
	if c.TimeoutSeconds < 1 || c.TimeoutSeconds > 3600 {
		return errors.New("config: timeout_seconds must be between 1 and 3600")
	}
	// Absurd caps are rejected rather than silently clamped: a
	// 1-byte tool cap would truncate every result into uselessness,
	// and a 1 GB cap (or a 1-token history) would defeat the limits
	// entirely. The bounds are generous — 1 KiB to 10 MiB per tool
	// result, 1K to 1M history tokens — so any sane tuning passes.
	if c.MaxToolResultBytes < minMaxToolResultBytes || c.MaxToolResultBytes > maxMaxToolResultBytes {
		return fmt.Errorf("config: max_tool_result_bytes must be between %d and %d", minMaxToolResultBytes, maxMaxToolResultBytes)
	}
	// 0 is auto (derive from the provider's window); a non-zero
	// value must be 1024–1M like before.
	if c.MaxHistoryTokens != 0 && (c.MaxHistoryTokens < minMaxHistoryTokens || c.MaxHistoryTokens > maxMaxHistoryTokens) {
		return fmt.Errorf("config: max_history_tokens must be 0 (auto) or between %d and %d", minMaxHistoryTokens, maxMaxHistoryTokens)
	}
	if c.Temperature != nil && (*c.Temperature < 0 || *c.Temperature > 2) {
		return errors.New("config: temperature must be between 0 and 2")
	}
	// P2-O5: the allow-all window is 1-120 minutes; 0 means "use the
	// default" (AllowAllWindow applies it) so hand-built configs
	// that never set the field still validate.
	if c.AllowAllTelegramChatsWindowMinutes < 0 || c.AllowAllTelegramChatsWindowMinutes > 120 {
		return errors.New("config: allow_all_telegram_chats_window_minutes must be between 1 and 120 (0 means the 10-minute default)")
	}
	// P2-O9: the per-chat daily budget is 0 (unlimited) or
	// 1000-10M tokens. A negative or absurd value is a typo, not a
	// tuning choice, and is rejected rather than silently clamped.
	if c.PerChatDailyTokenBudget != 0 && (c.PerChatDailyTokenBudget < 1000 || c.PerChatDailyTokenBudget > 10000000) {
		return errors.New("config: per_chat_daily_token_budget must be 0 (unlimited) or between 1000 and 10000000")
	}
	// F-08: the budget timezone must resolve to a real IANA zone;
	// an invalid zone fails Load/Save here rather than silently
	// staying on UTC (silent fallback = the budget keeps resetting
	// at 08:00 local, invisibly).
	if _, err := parseBudgetTimezone(c.BudgetTimezone); err != nil {
		return err
	}
	// Per-turn ceiling: 0 = default, negative = off (the
	// SoftStepBudget convention); a positive value outside
	// 1000-10M is a typo, rejected rather than clamped.
	if c.PerTurnTokenCeiling > 0 && (c.PerTurnTokenCeiling < 1000 || c.PerTurnTokenCeiling > 10000000) {
		return errors.New("config: per_turn_token_ceiling must be negative (off), 0 (default 65536), or between 1000 and 10000000")
	}
	// F-A18-11: the daily usage alert threshold is 0 (disabled)
	// or 1-10M tokens. It is an absolute count, independent of
	// the budget limit above — a threshold may be set (and will
	// fire) even with an unlimited budget, and may be above a
	// finite limit (the alert then fires when the final,
	// over-limit turn's spend reaches it). A negative or absurd
	// value is a typo and is rejected, like the budget itself.
	if c.DailyBudgetAlertThresholdTokens != 0 && (c.DailyBudgetAlertThresholdTokens < 1 || c.DailyBudgetAlertThresholdTokens > 10000000) {
		return errors.New("config: daily_budget_alert_threshold_tokens must be 0 (disabled) or between 1 and 10000000")
	}
	// F-A3-2: the pprof port is 0 (the 6060 default) or a valid TCP
	// port. A typo here must fail startup, not silently bind a
	// different port or leave the endpoint off that the operator
	// asked for.
	if c.Debug.PprofPort < 0 || c.Debug.PprofPort > 65535 {
		return errors.New("config: debug.pprof_port must be between 0 and 65535 (0 means the 6060 default)")
	}
	// M-E6: same rule for the control UI port, plus the two
	// loopback endpoints must not claim the same effective port
	// when both are enabled — that bind failure would otherwise
	// surface only as a startup warning.
	if c.ControlUI.Port < 0 || c.ControlUI.Port > 65535 {
		return errors.New("config: control_ui.port must be between 0 and 65535 (0 means the 8787 default)")
	}
	if c.ControlUI.Enabled && c.Debug.PprofEnabled && c.ControlUIPort() == c.DebugPprofPort() {
		return errors.New("config: control_ui.port must differ from debug.pprof_port when both are enabled")
	}
	if err := validateDataDirPath(c.DataDir); err != nil {
		return err
	}
	if fi, err := os.Stat(c.DataDir); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("config: data_dir %q exists and is not a directory", c.DataDir)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("config: data_dir %q: %w", c.DataDir, err)
	}
	if strings.TrimSpace(c.DefaultProvider) == "" {
		return errors.New("config: default_provider must not be empty")
	}
	defaultName := strings.ToLower(strings.TrimSpace(c.DefaultProvider))
	if !KnownProvider(defaultName) {
		return fmt.Errorf("config: unknown provider %q (supported providers: %s)", c.DefaultProvider, strings.Join(KnownProviderNames(), ", "))
	}
	// Every configured provider entry must name a known provider, agree
	// with its map key, and carry a usable base URL when one is set.
	for key, p := range c.Providers {
		entryName := strings.ToLower(strings.TrimSpace(key))
		if !KnownProvider(entryName) {
			return fmt.Errorf("config: unknown provider %q in providers (supported providers: %s)", key, strings.Join(KnownProviderNames(), ", "))
		}
		if strings.TrimSpace(p.Name) != "" && !strings.EqualFold(strings.TrimSpace(p.Name), key) {
			return fmt.Errorf("config: provider %q has mismatched name %q (name must match its key)", key, p.Name)
		}
		if strings.TrimSpace(p.BaseURL) != "" {
			if err := validateBaseURL(p.BaseURL); err != nil {
				return fmt.Errorf("config: provider %q: %w", key, err)
			}
		}
		// Credential pool (P2-4): every api_keys entry must be a
		// real key — an empty entry is a typo that would
		// otherwise be silently dropped, leaving the operator
		// believing a spare key exists — and the pool is capped
		// (MaxAPIKeysPerProvider). Errors name the provider and
		// index only, never a key value. This runs for spare
		// entries too, like the custom completeness check below.
		poolSize := len(p.APIKeys)
		if strings.TrimSpace(p.APIKey) != "" {
			poolSize++
		}
		if poolSize > MaxAPIKeysPerProvider {
			return fmt.Errorf("config: provider %q has %d keys in api_key/api_keys, more than the maximum %d", key, poolSize, MaxAPIKeysPerProvider)
		}
		for i, k := range p.APIKeys {
			if strings.TrimSpace(k) == "" {
				return fmt.Errorf("config: provider %q api_keys[%d] is empty (remove it or set a key)", key, i)
			}
		}
		// custom (P2-1) has no shipped defaults to merge in, so
		// an entry that exists must be complete — base_url and
		// model both set in the entry itself (the top-level
		// model does not complete a fallback entry, and there
		// is no default endpoint to fall back to). This runs
		// for a spare entry too: an incomplete custom can never
		// become usable by switching to it, so it fails at load
		// with the missing field named, not mid-turn.
		if entryName == "custom" {
			if strings.TrimSpace(p.BaseURL) == "" {
				return errors.New("config: provider \"custom\" requires a base URL (set providers.custom.base_url to the OpenAI-compatible endpoint, e.g. http://127.0.0.1:8791/v1)")
			}
			if strings.TrimSpace(p.Model) == "" {
				return errors.New("config: provider \"custom\" requires a model (set providers.custom.model)")
			}
		}
		// Free-pool router (M-H4): bounds + openrouter-only +
		// key-when-enabled, for spare entries too — an enabled
		// pool that cannot run must fail at load, not mid-turn.
		if err := validateFreePool(key, entryName, p); err != nil {
			return err
		}
	}
	// Fallback chain: every entry must be a known provider that is
	// actually configured (a chain entry that cannot be built is
	// worse than no entry — the turn would fail over into a build
	// error), with no duplicates. Listing the default again is
	// allowed: it is the head by construction and is dropped from
	// the list by FallbackChain.
	seenFallback := map[string]bool{}
	for _, name := range c.FallbackProviders {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			return errors.New("config: fallback_providers must not contain an empty entry")
		}
		if !KnownProvider(key) {
			return fmt.Errorf("config: unknown provider %q in fallback_providers (supported providers: %s)", name, strings.Join(KnownProviderNames(), ", "))
		}
		if _, ok := c.providerEntry(key); !ok {
			return fmt.Errorf("config: fallback provider %q is not in providers (configure providers.%s first)", name, key)
		}
		if key == defaultName {
			continue
		}
		if seenFallback[key] {
			return fmt.Errorf("config: duplicate provider %q in fallback_providers", name)
		}
		seenFallback[key] = true
	}
	// Aliases: the name must be a single token (no slash or
	// space — it is matched exactly, never split) and must not
	// shadow a real provider name; the target must resolve to a
	// known, configured provider with a non-empty model when one
	// is given.
	for alias, target := range c.ProviderAliases {
		if strings.TrimSpace(alias) == "" || strings.Contains(alias, "/") || strings.Contains(alias, " ") {
			return fmt.Errorf("config: invalid alias %q (aliases are single tokens: no slash or space)", alias)
		}
		if KnownProvider(strings.ToLower(strings.TrimSpace(alias))) {
			return fmt.Errorf("config: alias %q shadows a real provider name", alias)
		}
		if strings.TrimSpace(target) == "" {
			return fmt.Errorf("config: alias %q has an empty target (want a provider or provider/model route)", alias)
		}
		if _, _, err := c.ResolveRoute(target); err != nil {
			return fmt.Errorf("config: alias %q: %w", alias, err)
		}
	}
	active, ok := c.providerEntry(c.DefaultProvider)
	if !ok {
		return fmt.Errorf("config: default_provider %q is not in providers", c.DefaultProvider)
	}
	// Effective model: the provider's own model wins, else the global
	// model. One of them must be set or the provider has nothing to run.
	model := strings.TrimSpace(active.Model)
	if model == "" {
		model = strings.TrimSpace(c.Model)
	}
	if model == "" {
		return fmt.Errorf("config: provider %q has no model configured (set providers.%s.model or the top-level model)", c.DefaultProvider, defaultName)
	}
	if providerNeedsAPIKey(defaultName) && !active.HasAPIKey() {
		return fmt.Errorf("config: provider %q requires an API key (set providers.%s.api_key or api_keys, or ORION_API_KEY)", c.DefaultProvider, defaultName)
	}
	if strings.TrimSpace(c.TelegramToken) != "" && !telegramTokenPattern.MatchString(strings.TrimSpace(c.TelegramToken)) {
		return errors.New("config: telegram_token is not a valid Telegram bot token (expected <numeric bot id>:<20-64 characters>)")
	}
	// Telegram chat IDs are non-zero: positive for private chats,
	// negative for groups. Zero can never be a real chat.
	for _, id := range c.TelegramAllowedChats {
		if id == 0 {
			return errors.New("config: telegram_allowed_chats must not contain 0 (not a valid chat id)")
		}
	}
	// The owner is a Telegram user: positive ID only. A negative
	// (group) or otherwise invalid owner ID is a misconfiguration
	// that would silently leave owner-only operations unreachable,
	// so refuse it at load instead of guessing.
	if c.TelegramOwnerID < 0 {
		return errors.New("config: telegram_owner_id must be a positive Telegram user id (0 means unset: fall back to the first telegram_allowed_chats entry)")
	}
	// Sandbox root placement (system trees, "/") is validated
	// here only when the sandbox is enabled. The default root
	// is HOME-derived (<data_dir>/sandbox), so under a root
	// HOME it is /root/.orion/sandbox — inside the "/root"
	// system tree — and validating placement unconditionally
	// made startup as root fail. Under KA the default-on state
	// downgrades to warn-and-run off for such a root before
	// Validate (downgradeSandboxDefaultIfRootUnusable), so only
	// an explicitly enabled sandbox reaches this check with a
	// badly placed root, and it still fails. Disabled does not mean the
	// root is unused, though: code_exec forces Enabled=true on
	// this same config, so it does use the root while the
	// shell_exec sandbox is off. That use is fail-closed —
	// sandbox Prepare re-validates the resolved,
	// symlink-canonicalized root before creating anything and
	// refuses the call on failure — so a badly placed root
	// surfaces as a code_exec refusal, never an unsafe run.
	// While disabled, an explicitly set root therefore gets
	// only cheap, HOME-independent form sanity here (absolute
	// or empty, the same form check sandbox.Validate applies).
	// When enabled, placement is enforced here at load, with
	// two gaps Load cannot see: an empty root (Validate allows
	// it — it means "resolve the default") and a root that is
	// a symlink into a system tree (Validate is lexical only)
	// are both caught later at Prepare, not here.
	// sandbox.Config.Validate itself stays strict regardless
	// of Enabled: Prepare's canonical-root checks call it on a
	// bare Config{Root: ...} and rely on full validation.
	if c.Sandbox.Enabled {
		if err := c.Sandbox.Validate(); err != nil {
			return err
		}
	} else if root := strings.TrimSpace(c.Sandbox.Root); root != "" && !filepath.IsAbs(root) {
		return fmt.Errorf("sandbox: root %q must be an absolute path", c.Sandbox.Root)
	}
	// Image generation (P2-8a): absent means OFF. A present
	// section must be complete and spendable-only-as-configured —
	// a half-configured section fails at load with the missing
	// field named, never mid-turn after the model promised an
	// image. Anthropic is rejected by name: its API has no
	// /images/generations endpoint, so naming it can only be a
	// mistake. A normally-keyed provider without a key is
	// rejected unless base_url overrides the endpoint (a keyless
	// local image service is a legitimate target).
	if ig := c.ImageGeneration; ig != nil {
		provider := strings.ToLower(strings.TrimSpace(ig.Provider))
		if provider == "" {
			return errors.New("config: image_generation.provider must name a configured provider (or remove the image_generation section to keep image generation off)")
		}
		if !KnownProvider(provider) {
			return fmt.Errorf("config: image_generation.provider %q is not a supported provider (supported providers: %s)", ig.Provider, strings.Join(KnownProviderNames(), ", "))
		}
		if provider == "anthropic" {
			return errors.New("config: image_generation.provider \"anthropic\" has no images endpoint (name an OpenAI-compatible provider, or point image_generation.base_url at one via provider \"custom\")")
		}
		entry, ok := c.providerEntry(provider)
		if !ok {
			return fmt.Errorf("config: image_generation.provider %q is not in providers (configure providers.%s first)", ig.Provider, provider)
		}
		if strings.TrimSpace(ig.Model) == "" {
			return errors.New("config: image_generation.model must name the image model (there is no default — generation spends money on the model you choose)")
		}
		if strings.TrimSpace(ig.BaseURL) != "" {
			if err := validateBaseURL(strings.TrimSpace(ig.BaseURL)); err != nil {
				return fmt.Errorf("config: image_generation: %w", err)
			}
		} else if strings.TrimSpace(entry.BaseURL) == "" && imageProviderDefaultBaseURLs[provider] == "" {
			return fmt.Errorf("config: image_generation.provider %q has no base URL (set providers.%s.base_url or image_generation.base_url)", ig.Provider, provider)
		}
		if strings.TrimSpace(ig.BaseURL) == "" && providerNeedsAPIKey(provider) && !entry.HasAPIKey() {
			return fmt.Errorf("config: image_generation.provider %q requires an API key (set providers.%s.api_key or api_keys, or point image_generation.base_url at a keyless endpoint)", ig.Provider, provider)
		}
		if out := strings.TrimSpace(ig.OutputDir); out != "" && !filepath.IsAbs(out) && out != "~" && !strings.HasPrefix(out, "~/") {
			return fmt.Errorf("config: image_generation.output_dir %q must be an absolute or ~-prefixed path", ig.OutputDir)
		}
	}
	// Text-to-speech (P2-8b): OFF unless "enabled": true. A
	// present section only configures the backend; validation
	// rejects what is positively wrong — an unknown backend,
	// an unsafe voice name, a command template that cannot
	// work ({output} missing, unknown placeholder, empty
	// element, placeholder as the binary), or a relative
	// output_dir/model_dir/python — at load, with the field
	// named, never mid-turn. Model/runtime existence is a
	// call-time check in the tool, not a load failure.
	if tts := c.TextToSpeech; tts != nil {
		switch backend := strings.ToLower(strings.TrimSpace(tts.Backend)); backend {
		case "", "indic", "flite", "local":
		default:
			return fmt.Errorf("config: text_to_speech.backend %q is not supported (\"indic\" — Indic Tiny TTS Bengali local ONNX, \"flite\" — ffmpeg flite fallback, or \"local\" — a custom synthesizer command; set \"enabled\": false to keep text-to-speech off)", tts.Backend)
		}
		if voice := strings.TrimSpace(tts.Voice); voice != "" && !ttsVoicePattern.MatchString(voice) {
			return fmt.Errorf("config: text_to_speech.voice %q is not a valid voice name (letters, digits, - and _ only)", tts.Voice)
		}
		if len(tts.Command) > 0 {
			// The binary itself must be operator-chosen, never
			// a placeholder the model-influenced voice (or a
			// generated path) could fill (M-C9b review minor).
			if strings.ContainsAny(tts.Command[0], "{}") {
				return fmt.Errorf("config: text_to_speech.command first element %q must be the synthesizer binary, not a placeholder", tts.Command[0])
			}
			hasOutput := false
			for _, elem := range tts.Command {
				if strings.TrimSpace(elem) == "" {
					return errors.New("config: text_to_speech.command must not contain empty elements (it is an argv template, exec'd without a shell)")
				}
				if strings.Contains(elem, "{output}") {
					hasOutput = true
				}
				rest := elem
				for _, known := range []string{"{textfile}", "{output}", "{voice}"} {
					rest = strings.ReplaceAll(rest, known, "")
				}
				if strings.ContainsAny(rest, "{}") {
					return fmt.Errorf("config: text_to_speech.command element %q contains an unknown placeholder (known placeholders: {textfile}, {output}, {voice} — the text itself is never an argv element; it is in {textfile} and on stdin)", elem)
				}
			}
			if !hasOutput {
				return errors.New("config: text_to_speech.command must contain the {output} placeholder (the path the synthesizer writes WAV audio to)")
			}
		}
		if out := strings.TrimSpace(tts.OutputDir); out != "" && !filepath.IsAbs(out) && out != "~" && !strings.HasPrefix(out, "~/") {
			return fmt.Errorf("config: text_to_speech.output_dir %q must be an absolute or ~-prefixed path", tts.OutputDir)
		}
		if dir := strings.TrimSpace(tts.ModelDir); dir != "" && !filepath.IsAbs(dir) && dir != "~" && !strings.HasPrefix(dir, "~/") {
			return fmt.Errorf("config: text_to_speech.model_dir %q must be an absolute or ~-prefixed path", tts.ModelDir)
		}
		if py := strings.TrimSpace(tts.Python); py != "" && strings.Contains(py, "/") && !filepath.IsAbs(py) && py != "~" && !strings.HasPrefix(py, "~/") {
			return fmt.Errorf("config: text_to_speech.python %q must be a PATH name or an absolute or ~-prefixed path", tts.Python)
		}
	}
	// Speech-to-text (owner order 2026-12-11): OFF unless
	// "enabled": true. A present section is validated for what
	// is positively wrong — a malformed model/language/base_url
	// or a key with whitespace — at load, with the field named.
	// Enabled against the default Groq endpoint without a key
	// can only fail mid-voice-note, so it fails here instead;
	// an explicit base_url override may be a keyless local
	// service (the image_generation rule). The key value is
	// never echoed in an error.
	if stt := c.SpeechToText; stt != nil {
		if model := strings.TrimSpace(stt.Model); model != "" && !sttModelPattern.MatchString(model) {
			return fmt.Errorf("config: speech_to_text.model %q is not a valid model id", stt.Model)
		}
		if lang := strings.ToLower(strings.TrimSpace(stt.Language)); lang != "" && !sttLanguagePattern.MatchString(lang) {
			return fmt.Errorf("config: speech_to_text.language %q is not a valid language code (ISO code like \"bn\"/\"en\", or \"auto\" for endpoint detection)", stt.Language)
		}
		if base := strings.TrimSpace(stt.BaseURL); base != "" {
			if err := validateBaseURL(base); err != nil {
				return fmt.Errorf("config: speech_to_text: %w", err)
			}
		}
		if key := stt.APIKey; key != strings.TrimSpace(key) || strings.ContainsAny(key, " \t\r\n") {
			return errors.New("config: speech_to_text.api_key must not contain whitespace")
		}
		if stt.Enabled && strings.TrimSpace(stt.BaseURL) == "" && strings.TrimSpace(stt.APIKey) == "" {
			return errors.New("config: speech_to_text is enabled but speech_to_text.api_key is empty (the Groq endpoint needs a key; set api_key, point speech_to_text.base_url at a keyless endpoint, or set \"enabled\": false)")
		}
	}
	// Discord (M-E1, P2-13): absent/disabled means OFF, and a
	// staged section (token + allowlists, enabled=false) is
	// valid so the owner can flip one field. Shape errors are
	// rejected even while disabled — a snowflake typo found at
	// enable time is a bot that silently ignores its owner.
	// Enabling without a token, or with an empty user
	// allowlist, is refused outright: empty must never mean
	// everyone (the CheckTelegramAllowlist rule). The token
	// value is never echoed in an error.
	if dc := c.Discord; dc != nil {
		if tok := dc.Token; tok != strings.TrimSpace(tok) || strings.ContainsAny(tok, " \t\r\n") {
			return errors.New("config: discord.token must not contain whitespace")
		}
		for _, id := range dc.AllowedUserIDs {
			if !discordSnowflakePattern.MatchString(strings.TrimSpace(id)) {
				return fmt.Errorf("config: discord.allowed_user_ids entry %q is not a Discord snowflake id (digits only, as a string; enable Developer Mode in Discord and Copy User ID)", id)
			}
		}
		for _, id := range dc.AllowedChannelIDs {
			if !discordSnowflakePattern.MatchString(strings.TrimSpace(id)) {
				return fmt.Errorf("config: discord.allowed_channel_ids entry %q is not a Discord snowflake id (digits only, as a string; enable Developer Mode in Discord and Copy Channel ID)", id)
			}
		}
		if dc.Enabled && strings.TrimSpace(dc.Token) == "" {
			return errors.New("config: discord is enabled but discord.token is empty (create the bot in the Discord Developer Portal and put its token here, or set \"enabled\": false)")
		}
		if dc.Enabled && len(dedupeStrings(dc.AllowedUserIDs)) == 0 {
			return errors.New("config: discord is enabled but discord.allowed_user_ids is empty — an empty allowlist must never mean everyone; list the Discord user ids that may drive the agent")
		}
	}
	// Browser (P2-8c): absent means OFF. A present section enables
	// the local headless Chromium; an empty section is a complete
	// opt-in (auto-discovered binary), so validation only rejects
	// a binary value that cannot be an executable name/path — a
	// relative path with directories (ambiguous, cwd-dependent)
	// or control characters (it is exec'd directly, never through
	// a shell, so a newline can only be a mistake) — at load, with
	// the field named, never mid-turn.
	if br := c.Browser; br != nil {
		if binary := strings.TrimSpace(br.Binary); binary != "" {
			if strings.ContainsAny(binary, "\n\r\x00") {
				return fmt.Errorf("config: browser.binary %q must be a single executable name or path (no control characters; it is exec'd directly, never through a shell)", br.Binary)
			}
			if strings.Contains(binary, "/") && !filepath.IsAbs(binary) && binary != "~" && !strings.HasPrefix(binary, "~/") {
				return fmt.Errorf("config: browser.binary %q must be a PATH name or an absolute or ~-prefixed path", br.Binary)
			}
		}
		if sess := br.Session; sess != nil {
			if sess.FirefoxBiDiPort < 0 || sess.FirefoxBiDiPort > 65535 {
				return fmt.Errorf("config: browser.session.firefox_bidi_port %d must be 0 (9222 default) or 1-65535", sess.FirefoxBiDiPort)
			}
		}
	}
	// Background review (P2-10): OFF unless "enabled": true. A
	// present section's bounds are validated at load — a budget
	// too small to review anything, or an absurd one that defeats
	// the cap, is a typo, not a tuning choice, and is rejected
	// rather than silently clamped (the per-chat budget rule).
	if br := c.BackgroundReview; br != nil {
		if br.TokenBudget != 0 && (br.TokenBudget < 500 || br.TokenBudget > 100000) {
			return errors.New("config: background_review.token_budget must be 0 (the 4000 default) or between 500 and 100000")
		}
		if br.MinTurns != 0 && (br.MinTurns < 1 || br.MinTurns > 100) {
			return errors.New("config: background_review.min_turns must be 0 (the 3 default) or between 1 and 100")
		}
	}
	// Side calls (M-H5): absent means no routing. A present
	// section must name a known, configured provider that can
	// actually run (ResolveProviderModel: entry exists, model
	// resolves, key present for key-requiring providers) and
	// only known tasks, each once — a typo'd task would
	// otherwise silently leave that sub-task on main-model
	// prices while the owner believes it routes cheap.
	if sc := c.SideCalls; sc != nil {
		if strings.TrimSpace(sc.Provider) == "" {
			return errors.New("config: side_calls.provider must name a configured provider (or remove the side_calls section to keep side calls on the main model)")
		}
		if _, _, err := c.ResolveProviderModel(sc.Provider, sc.Model); err != nil {
			return fmt.Errorf("config: side_calls: %w", err)
		}
		seen := map[string]bool{}
		for _, task := range sc.Tasks {
			key := strings.ToLower(strings.TrimSpace(task))
			known := false
			for _, want := range SideCallTasks {
				if key == want {
					known = true
					break
				}
			}
			if !known {
				return fmt.Errorf("config: side_calls.tasks entry %q is not a side-call task (want one of: %s)", task, strings.Join(SideCallTasks, ", "))
			}
			if seen[key] {
				return fmt.Errorf("config: duplicate side_calls.tasks entry %q", task)
			}
			seen[key] = true
		}
	}
	if av := c.AuxVision; av != nil {
		if strings.TrimSpace(av.Provider) == "" {
			return errors.New("config: aux_vision.provider must name a configured provider (or remove the aux_vision section for auto-discovery)")
		}
		if _, _, err := c.ResolveProviderModel(av.Provider, av.Model); err != nil {
			return fmt.Errorf("config: aux_vision: %w", err)
		}
	}
	// Every trusted egress CIDR must parse AND pass the D4 bounds
	// (internal/egress): a typo here would otherwise silently leave
	// the range untrusted (fetch failures), and an out-of-bounds
	// range such as 0.0.0.0/0 would disable the SSRF guard the
	// trusted list is checked before. Fail loud at load.
	if _, err := egress.ParseTrustedCIDRs(c.TrustedEgressCIDRs); err != nil {
		return fmt.Errorf("config: trusted_egress_cidrs: %w", err)
	}
	// Same fail-loud rule for the trusted-proxy declaration
	// (F-23): a typo or a /0 here must never silently trust
	// every proxy the environment names.
	if _, err := egress.ParseTrustedProxies(c.TrustedProxies); err != nil {
		return fmt.Errorf("config: trusted_proxies: %w", err)
	}
	return nil
}

// tightenConfigPerms chmods a config file to 0600 when its current
// mode grants anything to group or others. Best effort: every error
// is swallowed so a read-only or oddly-owned file never breaks Load.
func tightenConfigPerms(path string) {
	// statecap29 r278: fd-bound regular-only chmod — Stat+path
	// Chmod chmodded a FIFO plant and raced a name swap.
	// Symlink-to-regular (dotfiles config) still tightened.
	f, err := filelock.OpenFile(path, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	if fi.Mode().Perm()&0o077 == 0 {
		return
	}
	_ = f.Chmod(0o600)
}

// validateBaseURL checks a provider base URL is an http(s) URL with a host.
func validateBaseURL(raw string) error {
	// Whitespace first, before url.Parse: a trailing/internal space
	// parses cleanly and the concatenation join then sends the
	// request to /v1%20/chat/completions (opaque provider 404
	// mid-turn), while a leading space fails Parse with gibberish
	// ("first path segment in URL cannot contain colon"). The image
	// and STT legs TrimSpace before calling here, so padded values
	// keep working there; the provider leg passes BaseURL verbatim.
	// A literal space is never a working endpoint path — the
	// working spelling is %20, which stays legal (basews1241).
	if strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return fmt.Errorf("base_url must not contain whitespace (remove the spaces; use %%20 for a space in the path)")
	}
	u, err := url.Parse(raw)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) && ue.Err != nil {
			err = ue.Err
		}
		return fmt.Errorf("base_url is not a valid URL: %v", err)
	}
	// Userinfo (https://user:pass@host/v1) is a credential riding
	// in the URL: consumers concatenate the base verbatim and
	// transport errors embed the raw URL, so any failure would
	// leak the password to log/Telegram/history — and with an
	// api_key set the Bearer header suppresses Go's userinfo
	// Basic auth, so it does not even work as auth (baseuser1243).
	// Refuse it before any check below echoes the raw base_url;
	// this error deliberately does not echo it either. Put the
	// credential in api_key instead.
	if u.User != nil {
		return fmt.Errorf("base_url must not carry userinfo (remove the user:pass@ part; use api_key for credentials)")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("base_url must use http or https")
	}
	if u.Host == "" {
		return fmt.Errorf("base_url must include a host")
	}
	// url.Parse only requires the port to be digits; it does not
	// range-check, so :0, :65536 or :99999 passed here and failed
	// only mid-turn at dial time ("address 99999: invalid port",
	// port 0 as a misleading "connection refused"). Refuse ports
	// outside 1-65535 at load time (baseport1242). Port() is
	// digits-only when non-empty (Parse guarantees it); bail as
	// soon as the value passes 65535 so a huge digit string
	// cannot overflow. No port / empty port dials the scheme
	// default and stays legal.
	if port := u.Port(); port != "" {
		n := 0
		for i := 0; i < len(port); i++ {
			n = n*10 + int(port[i]-'0')
			if n > 65535 {
				break
			}
		}
		if n < 1 || n > 65535 {
			return fmt.Errorf("base_url has invalid port %q (must be 1-65535)", port)
		}
	}
	// Consumers join the endpoint path by concatenation
	// (base + "/chat/completions"), so a query or fragment would
	// swallow the appended path and the request would go to the
	// bare base path. Refuse both at load time instead of failing
	// opaquely mid-turn (baseurl1240). The '#' check is on the raw
	// string because a bare trailing '#' parses to an empty
	// Fragment; a percent-encoded %23 in the path stays legal.
	if u.ForceQuery || u.RawQuery != "" {
		return fmt.Errorf("base_url must not carry a query string (remove the ?... part)")
	}
	if strings.Contains(raw, "#") {
		return fmt.Errorf("base_url must not carry a fragment (remove the #... part)")
	}
	return nil
}

// providerEntry finds a provider entry by name, case-insensitively, so
// "OpenAI" as default_provider still matches a configured "openai".
func (c *Config) providerEntry(name string) (ProviderConfig, bool) {
	for key, p := range c.Providers {
		if strings.EqualFold(key, name) {
			return p, true
		}
	}
	return ProviderConfig{}, false
}

// validateDataDirPath is the blank/relative data_dir rule shared
// by Validate (the Load path) and LoadDataDir: a data dir is
// never silently relative to wherever the process happens to run.
func validateDataDirPath(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("config: data_dir must not be empty")
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("config: data_dir %q must be an absolute path", dir)
	}
	return nil
}

// maxConfigFileBytes caps config.json: even with many provider
// entries a legitimate config is far below this (the mcp.json
// precedent caps at 1MiB); anything larger is a mistake or an
// attempt to exhaust memory at startup.
const maxConfigFileBytes = 4 << 20

// Bounded state-file read (statecap14 r262): plain os.ReadFile
// blocked forever on a FIFO at the config path and loaded an
// arbitrarily large file into memory at every start. O_NONBLOCK
// open, regular file only, cap+1 read, refuse over-cap (never
// truncate). Symlink-to-regular preserved (follow variant,
// statecap3/6/7 policy; local helper until internal/statefile
// promotes). Missing/corrupt semantics are the callers', unchanged.
func readConfigFileBounded(path string) ([]byte, error) {
	f, err := filelock.OpenFile(path, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("config file %q is not a regular file; refusing to load", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxConfigFileBytes {
		return nil, fmt.Errorf("config file %q over %d byte cap; refusing to load", path, maxConfigFileBytes)
	}
	return data, nil
}

// LoadDataDir resolves only the data directory: the default
// (~/.orion), overridden by the config file's data_dir field and
// then ORION_DATA_DIR — the same precedence Load applies. It
// decodes nothing else: offline report commands (`orion stats`)
// need the path, not the provider keys and Telegram token Load
// would pull into memory and validate (a missing API key must not
// block reading logs). A missing config file is the default dir,
// exactly as Load treats it; a malformed file is an error. The
// resolved data_dir is rejected when blank or relative, exactly
// as Load's Validate rejects it, instead of silently falling
// back to the default or a cwd-relative path.
func LoadDataDir(path string) (string, error) {
	def, err := DefaultE()
	if err != nil {
		return "", err
	}
	dir := def.DataDir
	if path == "" {
		path, err = DefaultPath()
		if err != nil {
			return "", err
		}
	}
	data, err := readConfigFileBounded(path)
	switch {
	case err == nil:
		var only struct {
			// Pointer: present-but-blank must be rejected like
			// Load rejects it, not mistaken for absent.
			DataDir *string `json:"data_dir"`
		}
		if err := json.Unmarshal(data, &only); err != nil {
			return "", fmt.Errorf("config: parse %s: %w", path, err)
		}
		if only.DataDir != nil {
			dir = *only.DataDir
		}
	case os.IsNotExist(err):
		// Defaults, as in Load.
	default:
		return "", fmt.Errorf("config: read %s: %w", path, err)
	}
	if v := os.Getenv("ORION_DATA_DIR"); v != "" {
		dir = v
	}
	// Validate the resolved value once, as Load's Validate does
	// after applyEnv: a bad file value the env overrides is not
	// an error, and a bad env value is.
	if err := validateDataDirPath(dir); err != nil {
		return "", err
	}
	return dir, nil
}

// Load reads a JSON config file. A missing file returns Default().
// Environment overrides (highest priority): ORION_PROVIDER,
// ORION_API_KEY, ORION_MODEL, ORION_TELEGRAM_TOKEN, ORION_DATA_DIR,
// ORION_SANDBOX (on/off), ORION_SANDBOX_ROOT.
// Load fails with a clear error when the home directory cannot be
// determined (the defaults are home-relative), instead of silently
// using a relative data directory.
func Load(path string) (*Config, error) {
	cfg, err := DefaultE()
	if err != nil {
		return nil, err
	}
	if path == "" {
		path, err = DefaultPath()
		if err != nil {
			return nil, err
		}
	}
	data, err := readConfigFileBounded(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg.snapshotFileSecrets()
			cfg.applyEnv()
			cfg.downgradeSandboxDefaultIfRootUnusable()
			return cfg, cfg.Validate()
		}
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	// Tighten a lax config file in place: the file may hold API keys
	// and a Telegram token, and users routinely hand-edit it with an
	// editor that creates it 0644 (or copy it in with looser modes).
	// Save already replaces such a file with a 0600 one, but a config
	// that is only ever *read* — the normal daemon/CLI path — would
	// otherwise stay world-readable forever. Best effort only: a
	// failed chmod (read-only filesystem, unusual ownership) must not
	// stop Orion from starting; the file is still read.
	tightenConfigPerms(path)
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	// KA: an explicit sandbox.enabled in the file (true OR false)
	// wins over the bwrap-dependent default DefaultE resolved —
	// in particular an owner's explicit off is never flipped.
	// Presence is what counts, so probe the raw file for the key;
	// an omitted key keeps the default. (The main unmarshal above
	// already applied the value; this only records the source.)
	var sandboxPresence struct {
		Sandbox *struct {
			Enabled *bool   `json:"enabled"`
			Root    *string `json:"root"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(data, &sandboxPresence); err == nil && sandboxPresence.Sandbox != nil {
		if sandboxPresence.Sandbox.Enabled != nil {
			cfg.sandboxSource = sandboxSourceExplicit
			// Retain the explicit file value: applyEnv below may
			// override the effective state and its provenance,
			// and Save must still write this choice, not delete
			// it (KA re-review P2).
			enabled := *sandboxPresence.Sandbox.Enabled
			cfg.fileSandboxEnabled = &enabled
		}
		if sandboxPresence.Sandbox.Root != nil {
			cfg.sandboxRootSource = sandboxRootExplicit
			root := *sandboxPresence.Sandbox.Root
			cfg.fileSandboxRoot = &root
		}
	}
	// Merge file entries over the defaults field-by-field (P1-8):
	// json.Unmarshal replaces a provider entry wholesale, so a file
	// that only sets providers.openai.api_key would otherwise zero
	// that entry's default model and base URL. Empty fields are
	// filled from the corresponding default entry; entries for
	// providers missing from the file entirely are restored from the
	// defaults; an entry for a genuinely new (unknown) name is left
	// alone so Validate can reject it.
	cfg.mergeProviderDefaults()
	if cfg.Providers == nil {
		cfg.Providers = map[string]ProviderConfig{}
	}
	cfg.snapshotFileSecrets()
	cfg.applyEnv()
	cfg.downgradeSandboxDefaultIfRootUnusable()
	return cfg, cfg.Validate()
}

// mergeProviderDefaults fills empty fields of each configured provider
// entry from the matching default entry, and restores any known
// provider the file did not mention at all.
func (c *Config) mergeProviderDefaults() {
	defaults := defaultConfig("").Providers
	if c.Providers == nil {
		c.Providers = map[string]ProviderConfig{}
	}
	for key, p := range c.Providers {
		def, ok := defaults[strings.ToLower(strings.TrimSpace(key))]
		if !ok {
			continue
		}
		if strings.TrimSpace(p.Name) == "" {
			p.Name = def.Name
		}
		if p.Model == "" {
			p.Model = def.Model
		}
		if p.BaseURL == "" {
			p.BaseURL = def.BaseURL
		}
		if p.APIKey == "" {
			p.APIKey = def.APIKey
		}
		if len(p.APIKeys) == 0 {
			p.APIKeys = def.APIKeys
		}
		c.Providers[key] = p
	}
	for name, def := range defaults {
		if _, ok := c.canonicalProviderKey(name); !ok {
			c.Providers[name] = def
		}
	}
}

// canonicalProviderKey returns the map key for a provider name,
// matched case-insensitively, so "OpenAI" finds the "openai" entry
// instead of creating a second, half-filled entry under a new key.
func (c *Config) canonicalProviderKey(name string) (string, bool) {
	for key := range c.Providers {
		if strings.EqualFold(key, name) {
			return key, true
		}
	}
	return "", false
}

// snapshotFileSecrets records the secrets as loaded from the file, so
// Save can tell an env-supplied secret (never persisted) from a
// deliberately stored one.
func (c *Config) snapshotFileSecrets() {
	c.fileAPIKeys = map[string]string{}
	for name, p := range c.Providers {
		c.fileAPIKeys[name] = p.APIKey
	}
	c.fileTelegram = c.TelegramToken
}

func (c *Config) applyEnv() {
	if v := os.Getenv("ORION_PROVIDER"); v != "" {
		c.DefaultProvider = v
	}
	if v := os.Getenv("ORION_API_KEY"); v != "" {
		// Resolve the canonical map key case-insensitively: storing
		// under the raw DefaultProvider ("OpenAI") would create a
		// second entry alongside the default "openai" one.
		key, ok := c.canonicalProviderKey(c.DefaultProvider)
		if !ok {
			key = c.DefaultProvider
		}
		p := c.Providers[key]
		p.APIKey = v
		c.Providers[key] = p
		if c.envAPIKeys == nil {
			c.envAPIKeys = map[string]string{}
		}
		c.envAPIKeys[key] = v
	}
	if v := os.Getenv("ORION_MODEL"); v != "" {
		c.Model = v
	}
	if v := os.Getenv("ORION_TELEGRAM_TOKEN"); v != "" {
		c.TelegramToken = v
		c.envTelegram = v
		c.envTelegramSet = true
	}
	if v := os.Getenv("ORION_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := os.Getenv("ORION_SANDBOX"); v != "" {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "on", "true", "1", "yes":
			c.Sandbox.Enabled = true
			c.sandboxSource = sandboxSourceEnv
		case "off", "false", "0", "no":
			c.Sandbox.Enabled = false
			c.sandboxSource = sandboxSourceEnv
		}
	}
	if v := os.Getenv("ORION_SANDBOX_ROOT"); v != "" {
		c.Sandbox.Root = v
		c.sandboxRootSource = sandboxRootEnv
	}
	if v := os.Getenv("ORION_PRICE_REFRESH"); v != "" {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "on", "true", "1", "yes":
			on := true
			c.PriceRefresh = &on
		case "off", "false", "0", "no":
			off := false
			c.PriceRefresh = &off
		}
	}
}

// Save writes the config as indented JSON, creating parent dirs.
// Secrets that still hold an environment-supplied value are restored
// to their file values first, so `Save` never persists an env-supplied
// API key or Telegram token to disk.
func (c *Config) Save(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if path == "" {
		path = filepath.Join(c.DataDir, "config.json")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("config: mkdir: %w", err)
	}
	out := *c
	// KA: a sandbox state that came from the bwrap-dependent
	// default or the environment is not an explicit operator
	// choice, so Save never cements the effective state — the
	// next load re-resolves the default against the host as it
	// is then (bwrap installed/removed), and an env-supplied
	// state is never persisted, like env secrets. But when an
	// explicit file choice sits UNDER an env override, Save
	// writes that retained choice instead of omitting the key:
	// omitting it would destroy the owner's explicit on/off on
	// any unrelated Save under ORION_SANDBOX (KA re-review P2).
	// The key is omitted only when no explicit choice exists.
	// A hand-built Config (source unset) marshals its Enabled
	// as set.
	if c.sandboxSource != "" && c.sandboxSource != sandboxSourceExplicit {
		if c.fileSandboxEnabled != nil {
			out.Sandbox.Enabled = *c.fileSandboxEnabled
		} else {
			out.Sandbox.OmitEnabledOnMarshal = true
		}
	}
	// Same rule for the root (review P2-1, KA re-review P2): a
	// HOME-derived default root or an ORION_SANDBOX_ROOT value
	// is not an explicit choice. Cementing the root saved
	// during a root-HOME downgrade would keep the KA default
	// downgraded OFF forever, even after HOME is fixed;
	// cementing an env root would persist env state. An
	// explicit file root under an env override is written from
	// the retained snapshot, not deleted; with no explicit
	// root the key is omitted. A hand-built Config (source
	// unset) marshals its Root as set.
	if c.sandboxRootSource != "" && c.sandboxRootSource != sandboxRootExplicit {
		if c.fileSandboxRoot != nil {
			out.Sandbox.Root = *c.fileSandboxRoot
		} else {
			out.Sandbox.OmitRootOnMarshal = true
		}
	}
	if len(c.envAPIKeys) > 0 {
		providers := make(map[string]ProviderConfig, len(c.Providers))
		for name, p := range c.Providers {
			if envVal, ok := c.envAPIKeys[name]; ok && p.APIKey == envVal {
				p.APIKey = c.fileAPIKeys[name]
			}
			providers[name] = p
		}
		out.Providers = providers
	}
	if c.envTelegramSet && c.TelegramToken == c.envTelegram {
		out.TelegramToken = c.fileTelegram
	}
	data, err := json.MarshalIndent(&out, "", "  ")
	if err != nil {
		return fmt.Errorf("config: marshal: %w", err)
	}
	// Atomic write, like memory's FileStore: temp file in the same
	// directory (0600), fsync, rename over the destination, fsync
	// the directory. A plain os.WriteFile can leave a torn
	// config.json behind on a crash mid-write (Load then fails to
	// parse and Orion will not start), and it never changes the
	// mode of a pre-existing file — a config.json created with
	// 0644 would stay world-readable, leaking the API keys and
	// Telegram token it holds. The rename replaces any such file
	// with a 0600 one.
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("config: create temp file: %w", err)
	}
	tmpName := tmp.Name()
	// Best-effort cleanup on any failure path; after a successful
	// rename the temp path no longer exists and Remove is a no-op.
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("config: chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("config: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("config: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("config: close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("config: rename temp file to %q: %w", path, err)
	}
	if err := syncConfigDir(dir); err != nil {
		return fmt.Errorf("config: sync data dir %q: %w", dir, err)
	}
	return nil
}

// syncConfigDir fsyncs a directory so renames into it survive a crash.
func syncConfigDir(dir string) error {
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced).
	d, err := filelock.OpenFile(dir, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("dir-sync: %q is not a directory; refusing to sync", dir)
	}
	return d.Sync()
}

// ActiveProvider returns the configured default provider entry and the
// effective model name (per-provider model wins, else Config.Model).
// It fills in an empty entry name from the default provider and
// rejects a provider with no effective model, so callers never hand
// the model layer a provider it cannot run.
func (c *Config) ActiveProvider() (ProviderConfig, error) {
	p, ok := c.providerEntry(c.DefaultProvider)
	if !ok {
		return ProviderConfig{}, fmt.Errorf("config: provider %q not configured", c.DefaultProvider)
	}
	if strings.TrimSpace(p.Name) == "" {
		p.Name = c.DefaultProvider
	}
	// Effective model: the provider's own model wins, else the global
	// model — the same rule Validate uses, so a config that validates
	// runs the model Validate checked.
	if strings.TrimSpace(p.Model) == "" {
		p.Model = c.Model
	}
	if strings.TrimSpace(p.Model) == "" {
		return ProviderConfig{}, fmt.Errorf("config: provider %q has no model configured (set providers.%s.model or the top-level model)", c.DefaultProvider, strings.ToLower(strings.TrimSpace(c.DefaultProvider)))
	}
	return p, nil
}

// FallbackChain returns the failover chain in order: the daemon
// default first, then FallbackProviders in configured order. The
// default is dropped when re-listed (it is the head by
// construction) and duplicates are removed, so the chain never
// tries a provider twice. The returned slice is a fresh copy.
func (c *Config) FallbackChain() []string {
	if c == nil {
		return nil
	}
	head := strings.ToLower(strings.TrimSpace(c.DefaultProvider))
	chain := []string{}
	seen := map[string]bool{}
	if head != "" {
		chain = append(chain, head)
		seen[head] = true
	}
	for _, name := range c.FallbackProviders {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		chain = append(chain, key)
	}
	return chain
}

// orFreeInPlay reports whether the or-free aggregator is actually
// set up: it is the default provider or listed in the fallback
// chain (P2-1). Mere presence of an "or-free" entry proves
// nothing — defaultConfig pre-populates one and Load merges the
// file over it, so every loaded config carries the entry whether
// or not the operator runs the aggregator. The default/fallback
// placement is the operator's own statement that it runs.
func (c *Config) orFreeInPlay() bool {
	if c == nil {
		return false
	}
	for _, name := range c.FallbackChain() {
		if name == "or-free" {
			return true
		}
	}
	return false
}

// openRouterInPlay reports whether OpenRouter is actually set up:
// its entry carries an API key (P2-1). Like or-free, the entry
// itself always exists in a merged config; the key is the setup.
func (c *Config) openRouterInPlay() bool {
	if c == nil {
		return false
	}
	entry, ok := c.providerEntry("openrouter")
	return ok && entry.HasAPIKey()
}

// ConfiguredProviderNames returns the providers the operator
// actually added, sorted — the /model picker's list. It is NOT
// KnownProviderNames (every supported provider) and NOT the keys
// of Providers: defaultConfig pre-populates an entry for every
// known provider but custom and Load merges the file over them,
// so a loaded config carries entries the operator never added.
// What counts as added, per provider:
//
//   - openai/deepseek/anthropic/openrouter: an API key is
//     configured (api_key or api_keys, incl. an env-supplied key
//     Load applied). The key is the setup (cf. openRouterInPlay);
//     a keyless entry cannot be switched to — the switch build
//     rejects it — so listing it would offer a dead button.
//   - custom: a complete entry (base_url and model set; Validate
//     enforces both). Custom has no shipped default entry, so a
//     complete one exists only because the operator added it.
//   - ollama/or-free (keyless local): the provider is the default
//     or in the fallback chain (cf. orFreeInPlay — placement is
//     the operator's statement it runs), or its entry differs
//     from the shipped default (its own base_url/model, or a
//     key), which only an operator edit produces. An entry
//     identical to the shipped default is indistinguishable from
//     the merged default and is not listed; a typed /model route
//     to it still resolves exactly as before.
//
// The default provider is always listed when its entry exists,
// even if it would fail the checks above (a hand-built or
// unvalidated config): it is what chats run on, and the picker
// must be able to mark it current. Validate already refuses a
// keyless key-requiring default at load, so in a running daemon
// this changes nothing.
func (c *Config) ConfiguredProviderNames() []string {
	if c == nil {
		return nil
	}
	var names []string
	for _, name := range KnownProviderNames() {
		if c.providerConfigured(name) {
			names = append(names, name)
		}
	}
	return names
}

// ConfiguredModel returns provider's effective configured model:
// the entry's own model, else the top-level model (the same
// fallback ResolveRoute applies). The entry lookup is
// case-insensitive (providerEntry), like everywhere else provider
// names are resolved: the picker asks for the lowercase name
// ConfiguredProviderNames listed, but the config file may spell
// the key "Custom" or "OpenAI", and a direct map lookup would
// miss it and dead-end the picker. ok is false when the provider
// has no entry or no model is configured at either level. A
// whitespace-only model counts as unset at both levels.
func (c *Config) ConfiguredModel(provider string) (string, bool) {
	if c == nil {
		return "", false
	}
	entry, ok := c.providerEntry(provider)
	if !ok {
		return "", false
	}
	if model := strings.TrimSpace(entry.Model); model != "" {
		return model, true
	}
	model := strings.TrimSpace(c.Model)
	return model, model != ""
}

// providerConfigured reports whether name counts as added under
// ConfiguredProviderNames' rules.
func (c *Config) providerConfigured(name string) bool {
	entry, ok := c.providerEntry(name)
	if !ok {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(c.DefaultProvider), name) {
		return true
	}
	switch {
	case providerNeedsAPIKey(name):
		return entry.HasAPIKey()
	case name == "custom":
		return strings.TrimSpace(entry.BaseURL) != "" && strings.TrimSpace(entry.Model) != ""
	default: // ollama, or-free: keyless local providers
		for _, chained := range c.FallbackChain() {
			if chained == name {
				return true
			}
		}
		if entry.HasAPIKey() {
			return true
		}
		def := defaultConfig("").Providers[name]
		return strings.TrimSpace(entry.BaseURL) != def.BaseURL ||
			strings.TrimSpace(entry.Model) != def.Model
	}
}

// customAutoInPlay reports whether the custom entry is a
// server-side aggregator running model `auto` (hcnauto515): an
// explicit base_url (Validate already requires one for custom)
// plus configured model auto, placed as default (isDefault) or
// in the fallback chain. A custom entry pinned to a concrete
// model is not an auto route and never captures bare `auto`.
func (c *Config) customAutoInPlay() (isDefault, inChain bool) {
	if c == nil {
		return false, false
	}
	entry, ok := c.providerEntry("custom")
	if !ok || strings.TrimSpace(entry.BaseURL) == "" ||
		!strings.EqualFold(strings.TrimSpace(entry.Model), "auto") {
		return false, false
	}
	isDefault = strings.EqualFold(strings.TrimSpace(c.DefaultProvider), "custom")
	for _, name := range c.FallbackChain() {
		if name == "custom" {
			inChain = true
			break
		}
	}
	return isDefault, inChain
}

// autoTarget resolves the `auto` route's target under the P2-1
// gate: a custom aggregator that IS the default provider running
// model auto wins first (the operator's chosen endpoint, e.g.
// HCN custom/auto), else the or-free aggregator cascade when
// or-free is in play, else OpenRouter's server-side auto model
// when openrouter has a key, else a custom aggregator in the
// fallback chain, else ok=false (auto is unavailable — an honest
// error at the call site, never a guessed model or a dial to an
// aggregator nobody started).
func (c *Config) autoTarget() (provider, modelName string, ok bool) {
	customDefault, customInChain := c.customAutoInPlay()
	if customDefault {
		return "custom", "auto", true
	}
	if c.orFreeInPlay() {
		return "or-free", "or-free", true
	}
	if c.openRouterInPlay() {
		return "openrouter", "openrouter/auto", true
	}
	if customInChain {
		return "custom", "auto", true
	}
	return "", "", false
}

// ShouldRefreshPrices reports whether the daemon should fetch
// live pricing at startup (M-F2, P2-4): only when openrouter or
// or-free is actually in play (the same gate as the auto route —
// a local-only Ollama config never egresses to openrouter.ai for
// prices) and the operator has not opted out with
// "price_refresh": false (or ORION_PRICE_REFRESH=off).
func (c *Config) ShouldRefreshPrices() bool {
	if c == nil {
		return false
	}
	if c.PriceRefresh != nil && !*c.PriceRefresh {
		return false
	}
	return c.orFreeInPlay() || c.openRouterInPlay()
}

// ResolveRoute resolves a /model route to a (provider, model) pair:
// an exact alias first, then the `auto` route (M-F1: server-side
// model selection — a configured custom aggregator (explicit
// base_url + model auto, hcnauto515), the or-free aggregator
// cascade when or-free is the default provider or in the fallback
// chain, else OpenRouter's openrouter/auto model when openrouter
// has an API key; a user alias named "auto" still wins, since
// aliases resolve first), then a "provider/model" route
// ("openrouter/auto", "or-free/auto" and "custom/auto" with an
// explicit base_url are the explicit auto forms; any other
// provider refuses `auto` rather than guessing a model), then a
// bare provider name (whose
// model is the entry's model, else the global model). The provider
// is returned as its canonical lowercase key.
// Resolution is exact-match only — deliberately no fuzzy
// family-matching (Orion Core picks a "best" versioned model when a
// bare family name matches several; Orion refuses to guess which
// model the operator meant and reports the ambiguity as an error
// instead: name the model explicitly). An unresolvable route is an
// error naming the problem; a resolvable route never consults the
// network, so it is safe to call for validation before switching.
func (c *Config) ResolveRoute(route string) (provider, modelName string, err error) {
	route = strings.TrimSpace(route)
	if route == "" {
		return "", "", errors.New("config: empty provider route")
	}
	// Aliases resolve first, case-insensitively, and an alias
	// value is itself a route (an alias may point at another
	// alias's target form, but alias-to-alias chains are NOT
	// followed: one expansion only, so a typo cannot loop).
	lookup := strings.ToLower(route)
	for alias, target := range c.ProviderAliases {
		if strings.ToLower(strings.TrimSpace(alias)) == lookup {
			route = strings.TrimSpace(target)
			if route == "" {
				return "", "", fmt.Errorf("config: alias %q has an empty target", alias)
			}
			break
		}
	}
	// The `auto` route (M-F1): server-side selection. The or-free
	// aggregator IS an auto route — its virtual "or-free" model
	// cascades across the live free pool server-side — so it wins
	// when it is actually set up (default provider or fallback
	// chain, P2-1: the merged config always carries an or-free
	// entry, so presence alone proves nothing); otherwise
	// OpenRouter's own auto model is used when openrouter carries
	// an API key. With neither, auto is an honest error, never a
	// guessed model.
	if strings.EqualFold(route, "auto") {
		if provider, modelName, ok := c.autoTarget(); ok {
			return provider, modelName, nil
		}
		return "", "", errors.New("config: auto route unavailable (make or-free the default provider or a fallback, set an openrouter API key, or configure a custom aggregator with base_url and model auto, for server-side model selection — or name a provider/model explicitly)")
	}
	providerPart, modelPart := route, ""
	if i := strings.Index(route, "/"); i >= 0 {
		providerPart, modelPart = route[:i], route[i+1:]
		// A slash promises a model. The model is everything
		// after the FIRST slash, slashes included: a
		// vendor/model id (openrouter's deepseek/deepseek-chat,
		// or-free's meta/muse-ember-1.1:free) travels in the
		// route as provider/vendor/model (M-J5). Empty
		// segments ("openrouter//x", a trailing slash) are a
		// typo, not a model id, and stay malformed.
		trimmed := strings.TrimSpace(modelPart)
		if trimmed == "" || strings.HasPrefix(trimmed, "/") ||
			strings.HasSuffix(trimmed, "/") || strings.Contains(trimmed, "//") {
			return "", "", fmt.Errorf("config: invalid route %q (want provider or provider/vendor/model)", route)
		}
	}
	provider = strings.ToLower(strings.TrimSpace(providerPart))
	if provider == "" {
		return "", "", fmt.Errorf("config: invalid route %q (missing provider)", route)
	}
	if !KnownProvider(provider) {
		return "", "", fmt.Errorf("config: unknown provider %q (supported providers: %s)", provider, strings.Join(KnownProviderNames(), ", "))
	}
	entry, ok := c.providerEntry(provider)
	if !ok {
		return "", "", fmt.Errorf("config: provider %q is not configured (supported providers: %s)", provider, strings.Join(KnownProviderNames(), ", "))
	}
	modelName = strings.TrimSpace(modelPart)
	// Explicit auto form ("openrouter/auto", "or-free/auto",
	// "custom/auto"): only providers with a real server-side
	// auto model accept it. Custom qualifies only with an
	// explicit base_url — that endpoint IS the aggregator doing
	// the selection (hcnauto515, e.g. HCN); without one there is
	// no endpoint to select anything, so it stays an honest
	// error naming the missing field.
	if strings.EqualFold(modelName, "auto") {
		switch provider {
		case "or-free":
			return provider, "or-free", nil
		case "openrouter":
			return provider, "openrouter/auto", nil
		case "custom":
			if strings.TrimSpace(entry.BaseURL) == "" {
				return "", "", errors.New("config: provider \"custom\" auto requires an explicit base_url (set providers.custom.base_url to the aggregator endpoint that does server-side model selection)")
			}
			return provider, "auto", nil
		default:
			return "", "", fmt.Errorf("config: provider %q has no server-side auto model (auto is available via the or-free aggregator, openrouter/auto, or a custom aggregator with an explicit base_url; name a model explicitly for %s)", provider, provider)
		}
	}
	if modelName == "" {
		modelName = strings.TrimSpace(entry.Model)
		if modelName == "" {
			modelName = strings.TrimSpace(c.Model)
		}
	}
	if modelName == "" {
		return "", "", fmt.Errorf("config: provider %q has no model configured (set providers.%s.model or the top-level model)", provider, provider)
	}
	return provider, modelName, nil
}

// AutoRouteExplanation explains, in one line, what `/model auto`
// resolves to under this config and why (M-F1): the route choice is
// stated, not hidden — which backend does the server-side
// selection, and that the turn log names the model that
// actually served each turn. It never consults the network.
func (c *Config) AutoRouteExplanation() string {
	if provider, _, ok := c.autoTarget(); ok {
		switch provider {
		case "or-free":
			return "Auto route: /model auto -> or-free/or-free (the local aggregator cascades across live free models server-side, tool-capable first, with cooldown + retry; the turn log names the model that actually served each turn)"
		case "custom":
			return "Auto route: /model auto -> custom/auto (the custom aggregator at providers.custom.base_url picks the model server-side; the turn log names the model that actually served each turn)"
		}
		return "Auto route: /model auto -> openrouter/openrouter/auto (OpenRouter picks the model server-side; the turn log names the model that actually served each turn)"
	}
	return "Auto route: /model auto is unavailable (make or-free the default provider or a fallback, set an openrouter API key, or configure a custom aggregator with base_url and model auto, for server-side model selection)"
}

// ResolveProviderModel resolves an explicit (provider, model) pair —
// the cron per-job override form (M-E5) — to the canonical provider
// key and the model that would actually run. Unlike ResolveRoute it
// takes the pair separately, so a model id containing "/" (the
// OpenRouter vendor/model form) survives intact instead of being
// parsed as a route. An empty model resolves to the entry's model,
// else the global model (the same fallback ResolveRoute uses), so a
// provider-only override still names an exact model. The provider
// must be known AND configured, and a key-requiring provider with no
// key configured is rejected here: a job pinned to it could never
// run, so it must fail at schedule time, not at fire time. No
// network is consulted and no secret is ever named in an error.
func (c *Config) ResolveProviderModel(provider, modelName string) (string, string, error) {
	if c == nil {
		return "", "", errors.New("config: no config loaded")
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return "", "", errors.New("config: empty provider")
	}
	if !KnownProvider(provider) {
		return "", "", fmt.Errorf("config: unknown provider %q (supported providers: %s)", provider, strings.Join(KnownProviderNames(), ", "))
	}
	entry, ok := c.providerEntry(provider)
	if !ok {
		return "", "", fmt.Errorf("config: provider %q is not configured (supported providers: %s)", provider, strings.Join(KnownProviderNames(), ", "))
	}
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		modelName = strings.TrimSpace(entry.Model)
		if modelName == "" {
			modelName = strings.TrimSpace(c.Model)
		}
	}
	if modelName == "" {
		return "", "", fmt.Errorf("config: provider %q has no model configured (set providers.%s.model or the top-level model)", provider, provider)
	}
	if providerNeedsAPIKey(provider) && !entry.HasAPIKey() {
		return "", "", fmt.Errorf("config: provider %q requires an API key (set providers.%s.api_key or api_keys, or ORION_API_KEY)", provider, provider)
	}
	return provider, modelName, nil
}

// maxBudgetTimezoneRunes bounds budget_timezone like cron's
// per-job timezone (parseCronTimezone in internal/tools; duplicated
// small here because config must not import tools).
const maxBudgetTimezoneRunes = 64

// parseBudgetTimezone resolves a budget_timezone value: "" or
// "UTC" is the legacy UTC day; anything else must be an IANA name
// time.LoadLocation accepts. "Local" is rejected: it is the host's
// zone, not an IANA name, so the budget day would silently change
// meaning if the daemon moved hosts. The daemon binary embeds
// tzdata via internal/tools, so resolution does not depend on host
// tzdata in production.
func parseBudgetTimezone(name string) (*time.Location, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "UTC" {
		return time.UTC, nil
	}
	if len([]rune(name)) > maxBudgetTimezoneRunes {
		return nil, fmt.Errorf("config: budget_timezone %q is too long (max %d characters)", name, maxBudgetTimezoneRunes)
	}
	if name == "Local" {
		return nil, fmt.Errorf("config: budget_timezone %q is not an IANA timezone name: use a zone like \"Asia/Singapore\" or \"America/New_York\" (or omit budget_timezone for UTC)", name)
	}
	for _, r := range name {
		if r <= ' ' || r == 0x7f {
			return nil, fmt.Errorf("config: budget_timezone %q must not contain whitespace or control characters (want an IANA name like \"Asia/Singapore\")", name)
		}
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("config: budget_timezone %q is not a known IANA timezone (want e.g. \"Asia/Singapore\" or \"America/New_York\")", name)
	}
	return loc, nil
}

// BudgetLocation resolves BudgetTimezone to the location the daily
// budget day resets in (F-08). "" or "UTC" returns time.UTC. An
// invalid zone is an error naming the zone — callers (app.Build)
// fail loudly instead of silently falling back to UTC.
func (c *Config) BudgetLocation() (*time.Location, error) {
	if c == nil {
		return time.UTC, nil
	}
	return parseBudgetTimezone(c.BudgetTimezone)
}
