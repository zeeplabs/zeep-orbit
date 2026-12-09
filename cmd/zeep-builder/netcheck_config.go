package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/builder"
)

// Environment variables of the network self-test (builder-network-isolation T1).
const (
	envCanaryPublic = "BUILDER_CANARY_PUBLIC_ADDR"
	envCanaryOrbit  = "BUILDER_CANARY_ORBIT_ADDR"
	envCanaryExtra  = "BUILDER_CANARY_EXTRA_ADDRS"
	envCheckEvery   = "BUILDER_NETWORK_CHECK_INTERVAL"
)

// loadNetCheckConfig reads the self-test settings. lookup distinguishes an
// unset variable from an empty one: BUILDER_CANARY_PUBLIC_ADDR unset keeps the
// default public canary, set to "" (or "off") disables it. Errors name the
// variable and never echo its value (it may name an internal host).
func loadNetCheckConfig(lookup func(string) (string, bool), npmRegistry string) (builder.NetCheckConfig, error) {
	cfg := builder.NetCheckConfig{PublicAddr: builder.DefaultPublicCanaryAddr}

	if v, set := lookup(envCanaryPublic); set {
		v = strings.TrimSpace(v)
		if strings.EqualFold(v, "off") {
			v = ""
		}
		if v != "" {
			if err := builder.ValidateAddr(v); err != nil {
				return cfg, fmt.Errorf("%s: %w", envCanaryPublic, err)
			}
		}
		cfg.PublicAddr = v
	}
	if v, _ := lookup(envCanaryOrbit); strings.TrimSpace(v) != "" {
		v = strings.TrimSpace(v)
		if err := builder.ValidateAddr(v); err != nil {
			return cfg, fmt.Errorf("%s: %w", envCanaryOrbit, err)
		}
		cfg.OrbitAddr = v
	}
	if v, _ := lookup(envCanaryExtra); strings.TrimSpace(v) != "" {
		for _, a := range strings.Split(v, ",") {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			if err := builder.ValidateAddr(a); err != nil {
				return cfg, fmt.Errorf("%s: %w", envCanaryExtra, err)
			}
			cfg.ExtraAddrs = append(cfg.ExtraAddrs, a)
		}
	}
	if v, _ := lookup(envCheckEvery); strings.TrimSpace(v) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil || d < builder.MinNetCheckInterval {
			return cfg, fmt.Errorf("%s must be a duration of at least %s (for example 5m)", envCheckEvery, builder.MinNetCheckInterval)
		}
		cfg.Interval = d
	}
	control, err := builder.ControlAddrFromRegistry(npmRegistry)
	if err != nil {
		return cfg, fmt.Errorf("BUILDER_NPM_REGISTRY: %w", err)
	}
	cfg.ControlAddr = control
	return cfg, nil
}
