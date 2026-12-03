package main

import (
	"testing"
	"time"

	"github.com/jarovkipt/lanfirst/internal/config"
)

func TestNeedsRestart(t *testing.T) {
	base := config.Config{Listen: "127.0.0.1:5354", Health: config.Health{Interval: 5 * time.Second, Timeout: time.Second}}

	same := base
	same.Entries = []config.Entry{{Pattern: "a.io", Target: "10.0.0.1", Port: 443}}
	if needsRestart(&base, &same) {
		t.Error("entry-only change: want no restart")
	}
	port := base
	port.Listen = "127.0.0.1:5399"
	if !needsRestart(&base, &port) {
		t.Error("listen change: want restart")
	}
	cadence := base
	cadence.Health.Interval = 10 * time.Second
	if !needsRestart(&base, &cadence) {
		t.Error("health interval change: want restart")
	}
}
