package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddEntryNormalisesAndValidates(t *testing.T) {
	c := &Config{}
	if err := c.AddEntry(Entry{Pattern: " *.Corp.IO. ", Target: " 10.0.0.5 "}); err != nil {
		t.Fatalf("AddEntry: %v", err)
	}
	got := c.Entries[0]
	if got.Pattern != "*.corp.io" || got.Target != "10.0.0.5" || got.Port != 443 {
		t.Fatalf("entry = %+v, want *.corp.io / 10.0.0.5 / 443", got)
	}
	// Same pattern in different case is a duplicate.
	if err := c.AddEntry(Entry{Pattern: "*.CORP.io", Target: "10.0.0.6"}); err == nil {
		t.Error("AddEntry case-variant duplicate: want error")
	}
	// RemoveEntry matches regardless of case / trailing dot.
	if !c.RemoveEntry("*.Corp.io.") {
		t.Error("RemoveEntry case-variant: want removed")
	}

	bad := []Entry{
		{Pattern: "", Target: "10.0.0.5"},
		{Pattern: "*.corp.io", Target: ""},
		{Pattern: "*.corp.io", Target: "proxy.corp.io"}, // hostname, not IPv4
		{Pattern: "*.corp.io", Target: "fd00::1"},       // IPv6
		{Pattern: "*.corp.io", Target: "10.0.0.5", Port: 70000},
		{Pattern: "*.corp.io", Target: "10.0.0.5", Port: -1},
		{Pattern: "bad name.io", Target: "10.0.0.5"},
		{Pattern: "*.", Target: "10.0.0.5"},
		{Pattern: "a..b", Target: "10.0.0.5"},
		{Pattern: "*.-corp.io", Target: "10.0.0.5"},
		{Pattern: "foo.*.io", Target: "10.0.0.5"},
	}
	for _, e := range bad {
		if err := (&Config{}).AddEntry(e); err == nil {
			t.Errorf("AddEntry(%+v): want error, got nil", e)
		}
	}
}

func TestAddExceptionRejectsInvalid(t *testing.T) {
	c := &Config{Entries: []Entry{{Pattern: "*.corp.io", Target: "10.0.0.5", Port: 443}}}
	if err := c.AddException("*.corp.io", "bad host"); err == nil {
		t.Error("AddException invalid: want error")
	}
	// Pattern argument is normalised too.
	if err := c.AddException("*.CORP.io", "status"); err != nil {
		t.Fatalf("AddException via case-variant pattern: %v", err)
	}
	if got := c.Entries[0].Except; len(got) != 1 || got[0] != "status.corp.io" {
		t.Fatalf("Except = %v", got)
	}
}

func TestLoadValidation(t *testing.T) {
	cases := []struct {
		name, yaml, wantErr string
	}{
		{"ok", "entries:\n  - pattern: \"*.Corp.io\"\n    target: 10.0.0.5\n", ""},
		{"wildcard listen ok", "listen: \"0.0.0.0:5354\"\n", ""},
		{"localhost listen ok", "listen: \"localhost:5354\"\n", ""},
		{"listen other host", "listen: \"192.168.1.2:5354\"\n", "host must be 127.0.0.1"},
		{"listen no port", "listen: \"127.0.0.1\"\n", "invalid listen"},
		{"hostname target", "entries:\n  - pattern: a.io\n    target: proxy.local\n", "must be an IPv4"},
		{"bad port", "entries:\n  - pattern: a.io\n    target: 10.0.0.5\n    port: 99999\n", "out of range"},
		{"bad exception", "entries:\n  - pattern: \"*.a.io\"\n    target: 10.0.0.5\n    except: [\"x y\"]\n", "exception"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(p, []byte(c.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(p)
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("Load: %v", err)
				}
				if len(cfg.Entries) > 0 && cfg.Entries[0].Pattern != "*.corp.io" {
					t.Errorf("pattern not normalised: %q", cfg.Entries[0].Pattern)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("Load err = %v, want containing %q", err, c.wantErr)
			}
		})
	}
}
