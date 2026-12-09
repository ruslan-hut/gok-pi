// types.go defines the WebSocket protocol message types and HTTP API request/response
// structures shared between agents, the control server, and the web UI.
//
// All WebSocket messages include a "type" field for routing and a "sent_at"/"timestamp"
// field for ordering. JSON field names use snake_case to match the React UI conventions.

package server

import (
	"encoding/json"
	"time"

	"gok-pi/battery/entity"
	"gok-pi/metrics/observers"
	"gok-pi/remote/server/email"
	"gok-pi/remote/server/recommend"
)

// HTTP header keys used for agent authentication and identification during WebSocket upgrade.
const (
	headerSharedSecret = "X-GOK-Shared-Secret" // Shared secret for agent auth
	headerAgentID      = "X-GOK-Agent-ID"      // Agent's unique device ID
	headerAgentEnv     = "X-GOK-Agent-Env"     // Agent's environment label (e.g., "production")
)

// Config holds the control server configuration, typically populated from CLI flags or YAML.
type Config struct {
	SharedSecret  string               // If set, agents must present this secret to connect
	UIStaticDir   string               // Path to the web UI build output (web/ui/dist/gok-ui/browser)
	AgentBinary   string               // Optional: explicit agent binary name in downloads dir
	VersionFile   string               // Name of the VERSION manifest file (default: "VERSION")
	ConfigStore   string               // Path to agent-configs.json persistence file
	SessionDB     string               // Path to SQLite session database
	UIUsername    string               // Fallback sign-in, role admin (empty with no OAuth = no auth)
	UIPassword    string               // Fallback sign-in password
	OAuth         OAuthConfig          // Sign-in with Wattbrews (evsys-back); see doc/access.md
	EmailProvider email.ProviderConfig // Brevo email provider settings
	EmailState    string               // Path to email-reports-state.json

	// EV charger integration (see chargers.go). An empty ChargerWebhookToken
	// disables the webhook endpoint entirely.
	ChargerWebhookToken string // Shared secret evsys presents on /api/webhooks/evsys
	ChargerLinks        string // Path to charger-links.json
	ChargerSessions     string // Path to charger-sessions.json

	// ServiceToken authorizes the read-only service API (/api/svc/v1/, P-188)
	// used by evsys-back. Empty disables that API. It must differ from
	// ChargerWebhookToken.
	ServiceToken string

	// Daily battery recommendations per agent and battery (P-179); advice
	// only, nothing is written to a battery. See doc/site-recommendation.md.
	Recommendations []recommend.Config
}

// TelemetrySnapshot is an alias for observers.Snapshot to avoid duplicating the struct definition.
type TelemetrySnapshot = observers.Snapshot

type AgentHello struct {
	Type      string          `json:"type"`
	Timestamp time.Time       `json:"timestamp"`
	Agent     AgentDescriptor `json:"agent"`
}

type AgentDescriptor struct {
	ID       string `json:"id"`
	Env      string `json:"env"`
	Hostname string `json:"hostname"`
	Version  string `json:"version"`
}

type AgentTelemetry struct {
	Type      string            `json:"type"`
	Timestamp time.Time         `json:"timestamp"`
	Agent     AgentDescriptor   `json:"agent"`
	Snapshot  TelemetrySnapshot `json:"snapshot"`
}

type AgentHeartbeat struct {
	Type      string            `json:"type"`
	Timestamp time.Time         `json:"timestamp"`
	Agent     AgentDescriptor   `json:"agent"`
	Spool     *AgentSpoolHealth `json:"spool,omitempty"`
	Board     *AgentBoardHealth `json:"board,omitempty"`
}

type AgentMessage struct {
	Type string `json:"type"`
}

type CommandRequest struct {
	Command string          `json:"command"`
	Target  string          `json:"target"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type OutgoingCommand struct {
	Type      string          `json:"type"`
	Command   string          `json:"command"`
	Target    string          `json:"target"`
	RequestID string          `json:"request_id"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

type ConfigPush struct {
	Type    string      `json:"type"`
	AgentID string      `json:"agent_id"`
	Config  AgentConfig `json:"config"`
	SentAt  time.Time   `json:"sent_at"`
	Request string      `json:"request_id,omitempty"`
}

type UIConfigUpdate struct {
	Type    string      `json:"type"`
	AgentID string      `json:"agent_id"`
	Config  AgentConfig `json:"config"`
	SentAt  time.Time   `json:"sent_at"`
	Message string      `json:"message"`
}

type AgentSummary struct {
	Agent    AgentDescriptor `json:"agent"`
	LastSeen time.Time       `json:"last_seen"`

	// Connected is false for an agent the server knows but has no connection
	// to; LastSeen is then when it was last heard from.
	Connected bool `json:"connected"`

	// LastTelemetryAt and TelemetryStalled describe the telemetry stream on its own.
	// LastSeen is refreshed by the 30s heartbeat as well, so it cannot distinguish a
	// healthy agent from one whose telemetry has gone silent. It is a pointer so an
	// agent that has sent no telemetry omits the field entirely: a zero time.Time
	// serializes as year 1 and renders as a real (absurd) date in the UI.
	LastTelemetryAt  *time.Time `json:"last_telemetry_at,omitempty"`
	TelemetryFrames  uint64     `json:"telemetry_frames"`
	TelemetryStalled bool       `json:"telemetry_stalled"`

	// Spool is the agent's own view of its uplink, as of its last heartbeat: a
	// backlog here means the agent is recording telemetry it cannot deliver.
	Spool *AgentSpoolHealth `json:"spool,omitempty"`

	// Board is the health of the device the agent runs on (SoC temperature and
	// Raspberry Pi throttling flags), as of its last heartbeat. Absent for agents
	// that are not on a Pi or predate the field.
	Board *AgentBoardHealth `json:"board,omitempty"`

	Telemetry           map[string]TelemetrySnapshot `json:"telemetry"`
	ScheduleGoalReached map[string]time.Time         `json:"schedule_goal_reached,omitempty"`
}

type AgentConfigSnapshot struct {
	Batteries           []entity.BatteryConfig `json:"batteries"`
	Schedules           []entity.Schedule      `json:"schedules"`
	ChargeSchedules     []entity.Schedule      `json:"charge_schedules"`
	ScheduleGoalReached map[string]time.Time   `json:"schedule_goal_reached,omitempty"`
}

type AgentConfigSync struct {
	Type   string              `json:"type"`
	Config AgentConfigSnapshot `json:"config"`
	SentAt time.Time           `json:"sent_at"`
}

type UITelemetryBroadcast struct {
	Type     string            `json:"type"`
	AgentID  string            `json:"agent_id"`
	Snapshot TelemetrySnapshot `json:"snapshot"`
	SentAt   time.Time         `json:"sent_at"`
}

type UIAgentSummaryBroadcast struct {
	Type    string       `json:"type"`
	Agent   AgentSummary `json:"agent"`
	SentAt  time.Time    `json:"sent_at"`
	Message string       `json:"message"`
}

type UIAgentRemovedBroadcast struct {
	Type    string    `json:"type"`
	AgentID string    `json:"agent_id"`
	SentAt  time.Time `json:"sent_at"`
}

type UIChargerSessionsBroadcast struct {
	Type     string           `json:"type"`
	Sessions []ChargerSession `json:"sessions"`
	SentAt   time.Time        `json:"sent_at"`
}

type AgentLogResponse struct {
	Type      string    `json:"type"`
	RequestID string    `json:"request_id"`
	Logs      string    `json:"logs"`
	Error     string    `json:"error,omitempty"`
	SentAt    time.Time `json:"sent_at"`
}

type LogRequest struct {
	Lines  int    `json:"lines,omitempty"`
	Stream string `json:"stream,omitempty"` // "agent" or "updater"
}

// AgentDiagResponse carries the agent's self-reported health. Diagnostics is kept
// as raw JSON: the agent owns the shape, and a control server that insists on
// parsing it would reject a newer agent reporting a field it has not been taught
// about — exactly the agent you most want to hear from.
type AgentDiagResponse struct {
	Type        string          `json:"type"`
	RequestID   string          `json:"request_id"`
	Diagnostics json.RawMessage `json:"diagnostics"`
	Error       string          `json:"error,omitempty"`
	SentAt      time.Time       `json:"sent_at"`
}

// BatteryScanRequest asks an agent to sweep an address range looking for its
// battery. Every field is optional: the agent fills the blanks from the
// battery's own configuration, which is the only place that knows them.
type BatteryScanRequest struct {
	Battery string `json:"battery,omitempty"`
	Range   string `json:"range,omitempty"`
	Port    int    `json:"port,omitempty"`
}

// AgentScanResponse carries the result of a battery scan. Like AgentDiagResponse
// the payload stays raw: the agent owns its shape, and a server that insisted on
// parsing it would reject a newer agent reporting a field it has not been taught
// about.
type AgentScanResponse struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id"`
	Scan      json.RawMessage `json:"scan,omitempty"`
	Error     string          `json:"error,omitempty"`
	SentAt    time.Time       `json:"sent_at"`
}

// AgentSpoolHealth is the uplink summary carried on every agent heartbeat. It
// mirrors wsclient.SpoolHealth; the two are separate so the agent can add fields
// without the server failing to decode the message.
type AgentSpoolHealth struct {
	Pending                 int64      `json:"pending"`
	OldestUndeliveredAgeSec int64      `json:"oldest_undelivered_age_sec,omitempty"`
	Appended                uint64     `json:"appended"`
	Delivered               uint64     `json:"delivered"`
	FlushErrors             uint64     `json:"flush_errors,omitempty"`
	LastDeliveryAt          *time.Time `json:"last_delivery_at,omitempty"`
	LastError               string     `json:"last_error,omitempty"`
}

// AgentBoardHealth mirrors sysinfo.Board, kept separate for the same reason as
// AgentSpoolHealth.
type AgentBoardHealth struct {
	TempC     *float64             `json:"temp_c,omitempty"`
	Throttled *AgentBoardThrottled `json:"throttled,omitempty"`
}

// AgentBoardThrottled is the decoded Raspberry Pi firmware throttling bitmask:
// the plain flags are the current state, the *Occurred ones are since boot.
type AgentBoardThrottled struct {
	Raw                   uint32 `json:"raw"`
	UnderVoltage          bool   `json:"under_voltage"`
	FreqCapped            bool   `json:"freq_capped"`
	Throttled             bool   `json:"throttled"`
	SoftTempLimit         bool   `json:"soft_temp_limit"`
	UnderVoltageOccurred  bool   `json:"under_voltage_occurred"`
	FreqCappedOccurred    bool   `json:"freq_capped_occurred"`
	ThrottledOccurred     bool   `json:"throttled_occurred"`
	SoftTempLimitOccurred bool   `json:"soft_temp_limit_occurred"`
}

// PriceLimits defines absolute price thresholds for auto-schedule filtering.
// A value of 0 means "no limit" (feature disabled for that direction).
type PriceLimits struct {
	ChargeLimitEurMWh    float64 `json:"charge_limit_eur_mwh"`    // max price to allow charging; 0 = no limit
	DischargeLimitEurMWh float64 `json:"discharge_limit_eur_mwh"` // min price to allow discharging; 0 = no limit
}
