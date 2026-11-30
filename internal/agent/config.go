package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
)

// Values baked in at build time by the server's agent builder (-ldflags -X).
var (
	EmbeddedServer   string
	EmbeddedToken    string
	EmbeddedPin      string
	EmbeddedDisabled string // comma separated features disabled locally
	Version          = "1.0.0"
)

// Config is persisted on disk (root-only readable).
type Config struct {
	Server           string   `json:"server"`
	DeviceID         string   `json:"device_id,omitempty"`
	Secret           string   `json:"secret,omitempty"`
	EnrollToken      string   `json:"enroll_token,omitempty"`
	CertPin          string   `json:"cert_pin,omitempty"`
	Transport        string   `json:"transport,omitempty"` // auto | wss | https
	DisabledFeatures []string `json:"disabled_features,omitempty"`
}

func ConfigDir() string {
	switch runtime.GOOS {
	case "windows":
		pd := os.Getenv("ProgramData")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		return filepath.Join(pd, "PoskillRMM")
	default:
		return "/etc/poskillrmm"
	}
}

func ConfigPath() string {
	if p := os.Getenv("POSKILL_AGENT_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(ConfigDir(), "agent.json")
}

func LoadConfig() (*Config, error) {
	b, err := os.ReadFile(ConfigPath())
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) Save() error {
	if err := os.MkdirAll(filepath.Dir(ConfigPath()), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := ConfigPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ConfigPath())
}
