package main

import (
	"strings"
	"testing"
	"time"
)

func lookupMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestLoadNetCheckConfig_Defaults(t *testing.T) {
	cfg, err := loadNetCheckConfig(lookupMap(nil), "http://registry-proxy:4873")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicAddr != "1.1.1.1:443" || cfg.OrbitAddr != "" || len(cfg.ExtraAddrs) != 0 ||
		cfg.Interval != 0 || cfg.ControlAddr != "registry-proxy:4873" {
		t.Fatalf("defaults: %+v", cfg)
	}
}

func TestLoadNetCheckConfig_NoRegistryMeansNoControl(t *testing.T) {
	cfg, err := loadNetCheckConfig(lookupMap(nil), "")
	if err != nil || cfg.ControlAddr != "" {
		t.Fatalf("got %+v, %v", cfg, err)
	}
}

func TestLoadNetCheckConfig_Overrides(t *testing.T) {
	cfg, err := loadNetCheckConfig(lookupMap(map[string]string{
		"BUILDER_CANARY_PUBLIC_ADDR":     "203.0.113.9:8443",
		"BUILDER_CANARY_ORBIT_ADDR":      "orbit.example:8080",
		"BUILDER_CANARY_EXTRA_ADDRS":     "db.example:5432, cache.example:6379,,",
		"BUILDER_NETWORK_CHECK_INTERVAL": "45s",
	}), "https://registry.example")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicAddr != "203.0.113.9:8443" || cfg.OrbitAddr != "orbit.example:8080" ||
		len(cfg.ExtraAddrs) != 2 || cfg.ExtraAddrs[1] != "cache.example:6379" ||
		cfg.Interval != 45*time.Second || cfg.ControlAddr != "registry.example:443" {
		t.Fatalf("overrides: %+v", cfg)
	}
}

// Set-but-empty (or "off") disables the public canary; unset keeps the default.
func TestLoadNetCheckConfig_PublicCanaryCanBeDisabled(t *testing.T) {
	for _, v := range []string{"", "off", "OFF", "  "} {
		cfg, err := loadNetCheckConfig(lookupMap(map[string]string{"BUILDER_CANARY_PUBLIC_ADDR": v}), "")
		if err != nil || cfg.PublicAddr != "" {
			t.Fatalf("value %q: %+v, %v", v, cfg, err)
		}
	}
}

// Errors name the variable and never echo the value (it may be an internal host).
func TestLoadNetCheckConfig_InvalidValues(t *testing.T) {
	tests := []struct {
		env, val string
	}{
		{"BUILDER_CANARY_PUBLIC_ADDR", "secret-host-without-port"},
		{"BUILDER_CANARY_ORBIT_ADDR", "secret-host:99999"},
		{"BUILDER_CANARY_EXTRA_ADDRS", "ok.example:1,secret-host"},
		{"BUILDER_NETWORK_CHECK_INTERVAL", "10s"},
		{"BUILDER_NETWORK_CHECK_INTERVAL", "soon"},
	}
	for _, tt := range tests {
		_, err := loadNetCheckConfig(lookupMap(map[string]string{tt.env: tt.val}), "")
		if err == nil {
			t.Fatalf("%s=%q must fail", tt.env, tt.val)
		}
		if !strings.Contains(err.Error(), tt.env) {
			t.Errorf("error should name %s: %v", tt.env, err)
		}
		if strings.Contains(err.Error(), "secret-host") || strings.Contains(err.Error(), tt.val) && tt.val != "10s" {
			t.Errorf("error echoes the value: %v", err)
		}
	}
	if _, err := loadNetCheckConfig(lookupMap(nil), "ftp://registry.example"); err == nil {
		t.Fatal("a non-http registry must fail")
	}
}
