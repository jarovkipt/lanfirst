package health

import (
	"net"
	"testing"
	"time"
)

func TestRecordHysteresis(t *testing.T) {
	c := New(time.Second, 2)
	tg := Target{IP: "10.0.0.1", Port: 443}
	c.SetTargets([]Target{tg})

	if c.Up(tg) {
		t.Fatal("unknown target must read as down")
	}
	steps := []struct {
		ok, wantUp bool
		why        string
	}{
		{true, true, "first probe sets state directly"},
		{true, true, "stays up"},
		{false, false, "one failure goes down at once"},
		{true, false, "first success after down: not yet (up_after=2)"},
		{false, false, "failure resets the streak"},
		{true, false, "streak 1"},
		{true, true, "streak 2 reaches up_after"},
	}
	for i, s := range steps {
		c.mu.Lock()
		c.record(tg, s.ok)
		c.mu.Unlock()
		if got := c.Up(tg); got != s.wantUp {
			t.Fatalf("step %d (%s): Up=%v, want %v", i, s.why, got, s.wantUp)
		}
	}
}

func TestRecordUpAfterOne(t *testing.T) {
	c := New(time.Second, 0) // clamped to 1
	tg := Target{IP: "10.0.0.1", Port: 443}
	c.SetTargets([]Target{tg})
	for _, ok := range []bool{true, false, true} {
		c.mu.Lock()
		c.record(tg, ok)
		c.mu.Unlock()
		if c.Up(tg) != ok {
			t.Fatalf("up_after=1: Up=%v after probe %v", c.Up(tg), ok)
		}
	}
}

func TestProbeAllRealListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	up := Target{IP: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port}
	dl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := Target{IP: "127.0.0.1", Port: dl.Addr().(*net.TCPAddr).Port}
	dl.Close()

	c := New(500*time.Millisecond, 1)
	c.SetTargets([]Target{up, down})
	c.probeAll()
	if !c.Up(up) || c.Up(down) {
		t.Fatalf("Up(listening)=%v Up(closed)=%v, want true/false", c.Up(up), c.Up(down))
	}

	ln.Close()
	c.probeAll()
	if c.Up(up) {
		t.Error("after listener closed: want down")
	}

	// Dropping a target forgets its state.
	c.SetTargets([]Target{down})
	if c.Up(up) {
		t.Error("removed target must read as down")
	}
}
