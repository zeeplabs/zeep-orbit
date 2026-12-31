package registry

import (
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/realtime"
)

// Dashboard writes re-register an app without its realtime config. Losing it
// until the next sync would disconnect everyone.
func TestRegisterKeepsRealtimeConfig(t *testing.T) {
	r := New()
	app := func(cfg *realtime.AppConfig) *App {
		return &App{Config: config.AppConfig{Name: "a"}, Realtime: cfg}
	}
	get := func() *realtime.AppConfig {
		got, _ := r.Get("a")
		return got.Realtime
	}
	first := &realtime.AppConfig{Enabled: true}
	r.Register(app(first))
	r.Register(app(nil))
	if get() != first {
		t.Fatal("re-register lost the realtime config")
	}
	// The database snapshot is authoritative.
	r.Replace(map[string]*App{"a": app(nil)}, SystemConfig{})
	if get() != nil {
		t.Fatal("replace kept a removed config")
	}
}
