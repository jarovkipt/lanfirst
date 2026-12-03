// Package config loads and watches the lanfirst daemon configuration.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"gopkg.in/yaml.v3"
)

// Entry is a single resolver entry: a match pattern routed to an internal target.
type Entry struct {
	Pattern string   `yaml:"pattern"`          // e.g. "*.example.com" or "app.example.internal"
	Target  string   `yaml:"target"`           // internal IP of the reverse proxy, e.g. "192.168.1.10"
	Port    int      `yaml:"port"`             // TCP port used for the health-check, default 443
	Except  []string `yaml:"except,omitempty"` // hostnames/patterns under Pattern kept on public DNS
}

// Health controls the reachability probe cadence.
type Health struct {
	Interval time.Duration `yaml:"interval"`
	Timeout  time.Duration `yaml:"timeout"`
	UpAfter  int           `yaml:"up_after"` // consecutive successes before a down target is up again
}

// Config is the full daemon configuration.
type Config struct {
	Listen   string   `yaml:"listen"`   // "127.0.0.1:5354"
	Health   Health   `yaml:"health"`   //
	TTL      uint32   `yaml:"ttl"`      // DNS TTL (seconds) for internal answers
	Upstream []string `yaml:"upstream"` // explicit fallback DNS servers; empty = auto from scutil --dns
	Entries  []Entry  `yaml:"entries"`
}

// DefaultPath returns ~/.config/lanfirst/config.yaml.
func DefaultPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "lanfirst", "config.yaml")
}

// Load reads and validates the config file, applying sensible defaults.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Listen == "" {
		c.Listen = "127.0.0.1:5354"
	}
	if c.Health.Interval == 0 {
		c.Health.Interval = 5 * time.Second
	}
	if c.Health.Timeout == 0 {
		c.Health.Timeout = time.Second
	}
	if c.Health.UpAfter == 0 {
		c.Health.UpAfter = 2
	}
	if c.TTL == 0 {
		// Low TTL keeps the OS resolver cache short-lived so toggling routing
		// (and reachability failover) is reflected quickly. It also caps the TTL
		// of forwarded public-mode answers (see resolver.clampTTL).
		c.TTL = 1
	}
	for i := range c.Entries {
		if c.Entries[i].Port == 0 {
			c.Entries[i].Port = 443
		}
	}
}

func (c *Config) validate() error {
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("invalid listen %q: %w", c.Listen, err)
	}
	if _, err := c.ListenPort(); err != nil {
		return err
	}
	// lanfirst-resolverd always writes "nameserver 127.0.0.1" into /etc/resolver,
	// so the daemon must be reachable there.
	switch host {
	case "127.0.0.1", "localhost", "0.0.0.0", "":
	default:
		return fmt.Errorf("invalid listen %q: host must be 127.0.0.1 (the /etc/resolver files point there)", c.Listen)
	}
	if c.Health.UpAfter < 1 {
		return fmt.Errorf("health.up_after must be at least 1, got %d", c.Health.UpAfter)
	}
	for i := range c.Entries {
		normaliseEntry(&c.Entries[i])
		if err := validateEntry(c.Entries[i]); err != nil {
			return err
		}
	}
	return nil
}

// normaliseName trims whitespace and a trailing dot and lowercases, so patterns
// and exceptions compare the way resolver.matchPattern matches.
func normaliseName(s string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "."))
}

// normaliseEntry canonicalises an entry in place (pattern, target, exceptions).
func normaliseEntry(e *Entry) {
	e.Pattern = normaliseName(e.Pattern)
	e.Target = strings.TrimSpace(e.Target)
	for i := range e.Except {
		e.Except[i] = normaliseName(e.Except[i])
	}
}

// validateEntry checks a normalised entry: the match pattern and exceptions are
// hostnames (optionally "*."-prefixed), the internal target is an IPv4 address
// (A answers carry only IPv4), and the health-check port is a valid TCP port.
func validateEntry(e Entry) error {
	if e.Pattern == "" {
		return fmt.Errorf("entry with empty pattern")
	}
	if !validPattern(e.Pattern) {
		return fmt.Errorf("entry %q: pattern must be a hostname, optionally starting with \"*.\"", e.Pattern)
	}
	if e.Target == "" {
		return fmt.Errorf("entry %q has empty target", e.Pattern)
	}
	if ip := net.ParseIP(e.Target); ip == nil || ip.To4() == nil {
		return fmt.Errorf("entry %q: target %q must be an IPv4 address", e.Pattern, e.Target)
	}
	if e.Port < 1 || e.Port > 65535 {
		return fmt.Errorf("entry %q: port %d out of range 1-65535", e.Pattern, e.Port)
	}
	for _, ex := range e.Except {
		if !validPattern(ex) {
			return fmt.Errorf("entry %q: exception %q must be a hostname, optionally starting with \"*.\"", e.Pattern, ex)
		}
	}
	return nil
}

// validPattern reports whether s is a lowercase hostname, optionally prefixed by
// "*.": dot-separated labels of [a-z0-9-], each 1-63 chars, not starting or
// ending with '-'.
func validPattern(s string) bool {
	s = strings.TrimPrefix(s, "*.")
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// ResolverDomains returns the distinct parent domains to route to lanfirst, one
// per /etc/resolver file: each entry's pattern with a leading "*." stripped,
// lowercased, deduped and sorted. Mirrors the matching in resolver.matchPattern.
func (c *Config) ResolverDomains() []string {
	seen := map[string]struct{}{}
	var out []string
	for _, e := range c.Entries {
		d := strings.ToLower(strings.TrimSuffix(e.Pattern, "."))
		d = strings.TrimPrefix(d, "*.")
		if d == "" {
			continue
		}
		if _, ok := seen[d]; ok {
			continue
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// ListenPort parses the port from the Listen address (e.g. "127.0.0.1:5354").
func (c *Config) ListenPort() (int, error) {
	_, portStr, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return 0, fmt.Errorf("parse listen %q: %w", c.Listen, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return 0, fmt.Errorf("parse listen port %q: %w", portStr, err)
	}
	return port, nil
}

// AddEntry appends a resolver entry after normalising, applying defaults and
// validating it. It rejects a pattern that already exists (dedupe by pattern).
func (c *Config) AddEntry(e Entry) error {
	if e.Port == 0 {
		e.Port = 443
	}
	normaliseEntry(&e)
	if err := validateEntry(e); err != nil {
		return err
	}
	for _, ex := range c.Entries {
		if ex.Pattern == e.Pattern {
			return fmt.Errorf("entry %q already exists", e.Pattern)
		}
	}
	c.Entries = append(c.Entries, e)
	return nil
}

// RemoveEntry drops the entry with the given pattern, returning whether one was
// removed.
func (c *Config) RemoveEntry(pattern string) bool {
	pattern = normaliseName(pattern)
	for i, e := range c.Entries {
		if e.Pattern == pattern {
			c.Entries = append(c.Entries[:i], c.Entries[i+1:]...)
			return true
		}
	}
	return false
}

// AddException adds an exception hostname/pattern to the entry with the given
// pattern. The exception is trimmed and lowercased to match resolver.matchPattern,
// and a short/relative label is qualified against the wildcard's base domain (see
// qualifyException). It errors if no such entry exists or the exception is already
// present.
func (c *Config) AddException(pattern, except string) error {
	except = normaliseName(except)
	if except == "" {
		return fmt.Errorf("empty exception")
	}
	pattern = normaliseName(pattern)
	for i := range c.Entries {
		if c.Entries[i].Pattern != pattern {
			continue
		}
		except = qualifyException(c.Entries[i].Pattern, except)
		if !validPattern(except) {
			return fmt.Errorf("exception %q must be a hostname, optionally starting with \"*.\"", except)
		}
		for _, ex := range c.Entries[i].Except {
			if ex == except {
				return fmt.Errorf("exception %q already exists for %q", except, pattern)
			}
		}
		c.Entries[i].Except = append(c.Entries[i].Except, except)
		return nil
	}
	return fmt.Errorf("no entry with pattern %q", pattern)
}

// qualifyException expands a short/relative exception label against a wildcard
// entry's base domain, so a user can type "dl" under "*.plshackme.com" and get
// "dl.plshackme.com" (and "*.dev" -> "*.dev.plshackme.com"). A value already
// within the base domain, or an entry whose pattern is not a wildcard, is
// returned unchanged. The result is what resolver.matchPattern compares against
// the full queried name, so unqualified labels would otherwise never match.
func qualifyException(pattern, except string) string {
	base := strings.ToLower(strings.TrimSuffix(pattern, "."))
	if !strings.HasPrefix(base, "*.") {
		return except // non-wildcard entry: exceptions are exact
	}
	base = base[2:]
	if base == "" {
		return except
	}
	stripped := strings.TrimPrefix(except, "*.")
	if stripped == base || strings.HasSuffix(stripped, "."+base) {
		return except // already qualified
	}
	return except + "." + base
}

// RemoveException drops an exception from the entry with the given pattern,
// returning whether one was removed. It errors only if the entry is missing.
func (c *Config) RemoveException(pattern, except string) (bool, error) {
	except = normaliseName(except)
	pattern = normaliseName(pattern)
	for i := range c.Entries {
		if c.Entries[i].Pattern != pattern {
			continue
		}
		except = qualifyException(c.Entries[i].Pattern, except)
		for j, ex := range c.Entries[i].Except {
			if ex == except {
				c.Entries[i].Except = append(c.Entries[i].Except[:j], c.Entries[i].Except[j+1:]...)
				return true, nil
			}
		}
		return false, nil
	}
	return false, fmt.Errorf("no entry with pattern %q", pattern)
}

// Save atomically writes the config to path (temp file in the same dir + rename).
// NB: this serialises via yaml.Marshal and so does not preserve comments — the
// config is app-managed; the annotated template lives in config.example.yaml.
func Save(path string, c *Config) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*.yaml.tmp")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once renamed
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp into place: %w", err)
	}
	return nil
}

// Watch calls onChange whenever the config file is written. It debounces rapid
// editor writes. Blocks until ctx-equivalent stop channel is closed.
func Watch(path string, onChange func(), stop <-chan struct{}) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()
	// Watch the parent dir: editors often replace the file (rename), which
	// drops a watch placed directly on the file.
	if err := w.Add(filepath.Dir(path)); err != nil {
		return err
	}

	var timer *time.Timer
	for {
		select {
		case <-stop:
			return nil
		case ev := <-w.Events:
			if filepath.Clean(ev.Name) != filepath.Clean(path) {
				continue
			}
			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(200*time.Millisecond, onChange)
		case err := <-w.Errors:
			if err != nil {
				return err
			}
		}
	}
}
