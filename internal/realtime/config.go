package realtime

import "encoding/json"

// AppConfig is one app's realtime settings as every pod holds them in memory.
type AppConfig struct {
	Enabled        bool
	AllowedOrigins []string
	// Quotas overrides the installation limits; empty means the defaults.
	Quotas json.RawMessage
	Policy Policy
}
