// Control Server is the central monitoring and command hub for GOK-Pi agents.
//
// It accepts WebSocket connections from agents and the web UI, aggregates
// telemetry, persists agent configs, fetches electricity prices, generates
// auto-schedules, and tracks charge/discharge energy sessions.
//
// Usage:
//
//	go run ./cmd/controlserver -config /etc/gok-cs/config.yml
package main

import (
	"flag"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/ilyakaznacheev/cleanenv"

	"gok-pi/remote/server"
	"gok-pi/remote/server/email"
	"gok-pi/remote/server/recommend"
)

type CSConfig struct {
	Addr          string               `yaml:"addr" env:"CONTROL_ADDR" env-default:":8080"`
	Secret        string               `yaml:"secret" env:"CONTROL_SECRET" env-default:""`
	Static        string               `yaml:"static" env:"CONTROL_STATIC" env-default:""`
	AgentBinary   string               `yaml:"agent_binary" env:"GOK_CONTROL_AGENT_BINARY" env-default:""`
	VersionFile   string               `yaml:"version_file" env:"GOK_CONTROL_VERSION_FILE" env-default:"VERSION"`
	ConfigStore   string               `yaml:"config_store" env-default:"data/agent-configs.json"`
	SessionDB     string               `yaml:"session_db" env-default:"data/sessions.db"`
	UIUsername    string               `yaml:"ui_username" env:"GOK_UI_USERNAME" env-default:""`
	UIPassword    string               `yaml:"ui_password" env:"GOK_UI_PASSWORD" env-default:""`
	OAuth         OAuthConfig          `yaml:"oauth"`
	LogFile       string               `yaml:"log_file" env:"GOK_CS_LOG_FILE" env-default:""`
	EmailProvider email.ProviderConfig `yaml:"email_provider"`
	EmailState    string               `yaml:"email_state" env-default:"data/email-reports-state.json"`

	// EV charger integration. ChargerToken is the shared secret evsys presents
	// on /api/webhooks/evsys; leaving it empty disables the endpoint.
	ChargerToken    string `yaml:"charger_token" env:"GOK_CHARGER_TOKEN" env-default:""`
	ChargerLinks    string `yaml:"charger_links" env-default:"data/charger-links.json"`
	ChargerSessions string `yaml:"charger_sessions" env-default:"data/charger-sessions.json"`

	// ServiceToken authorizes the read-only service API for evsys-back
	// (/api/svc/v1/); empty disables it. See doc/service-api.md.
	ServiceToken string `yaml:"service_token" env:"GOK_SERVICE_TOKEN" env-default:""`

	// Daily battery recommendations (advice only); see doc/site-recommendation.md.
	Recommendations []recommend.Config `yaml:"recommendations"`
}

// OAuthConfig is sign-in with Wattbrews accounts through the evsys-back
// authorization server. All of issuer, client_id, client_secret and
// redirect_uri are needed to enable it; see doc/access.md.
type OAuthConfig struct {
	Issuer       string `yaml:"issuer" env:"GOK_OAUTH_ISSUER" env-default:""`
	ClientID     string `yaml:"client_id" env:"GOK_OAUTH_CLIENT_ID" env-default:""`
	ClientSecret string `yaml:"client_secret" env:"GOK_OAUTH_CLIENT_SECRET" env-default:""`
	RedirectURI  string `yaml:"redirect_uri" env:"GOK_OAUTH_REDIRECT_URI" env-default:""`
	// Resource defaults to the origin of RedirectURI.
	Resource string `yaml:"resource" env:"GOK_OAUTH_RESOURCE" env-default:""`
}

func main() {
	configPath := flag.String("config", "", "path to YAML config file")
	flag.Parse()

	var cfg CSConfig
	if *configPath != "" {
		if err := cleanenv.ReadConfig(*configPath, &cfg); err != nil {
			slog.Error("failed to load config file", slog.Any("error", err))
			os.Exit(1)
		}
	} else {
		if err := cleanenv.ReadEnv(&cfg); err != nil {
			slog.Error("failed to read env config", slog.Any("error", err))
			os.Exit(1)
		}
	}

	var logWriter io.Writer = os.Stdout
	if cfg.LogFile != "" {
		f, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			slog.Error("failed to open log file", slog.Any("error", err))
			os.Exit(1)
		}
		defer f.Close()
		logWriter = f
	}

	logger := slog.New(slog.NewTextHandler(logWriter, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	srv := server.New(server.Config{
		SharedSecret:  strings.TrimSpace(cfg.Secret),
		UIStaticDir:   strings.TrimSpace(cfg.Static),
		AgentBinary:   strings.TrimSpace(cfg.AgentBinary),
		VersionFile:   strings.TrimSpace(cfg.VersionFile),
		ConfigStore:   strings.TrimSpace(cfg.ConfigStore),
		SessionDB:     strings.TrimSpace(cfg.SessionDB),
		UIUsername:    strings.TrimSpace(cfg.UIUsername),
		UIPassword:    strings.TrimSpace(cfg.UIPassword),
		OAuth: server.OAuthConfig{
			Issuer:       strings.TrimSpace(cfg.OAuth.Issuer),
			ClientID:     strings.TrimSpace(cfg.OAuth.ClientID),
			ClientSecret: strings.TrimSpace(cfg.OAuth.ClientSecret),
			RedirectURI:  strings.TrimSpace(cfg.OAuth.RedirectURI),
			Resource:     strings.TrimSpace(cfg.OAuth.Resource),
		},
		EmailProvider: cfg.EmailProvider,
		EmailState:    strings.TrimSpace(cfg.EmailState),

		ChargerWebhookToken: strings.TrimSpace(cfg.ChargerToken),
		ChargerLinks:        strings.TrimSpace(cfg.ChargerLinks),
		ChargerSessions:     strings.TrimSpace(cfg.ChargerSessions),

		ServiceToken: strings.TrimSpace(cfg.ServiceToken),

		Recommendations: cfg.Recommendations,
	}, logger)

	logger.Info("starting control server", slog.String("addr", cfg.Addr))

	if err := srv.ListenAndServe(cfg.Addr); err != nil {
		logger.Error("control server exited", slog.Any("error", err))
		os.Exit(1)
	}
}
