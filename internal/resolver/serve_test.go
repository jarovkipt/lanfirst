package resolver

import (
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/jarovkipt/lanfirst/internal/config"
	"github.com/jarovkipt/lanfirst/internal/health"
	"github.com/miekg/dns"
)

// fakeWriter captures the response ServeDNS writes. net selects whether the
// "client" appears to have connected over UDP or TCP.
type fakeWriter struct {
	net string
	msg *dns.Msg
}

func (f *fakeWriter) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5354}
}
func (f *fakeWriter) RemoteAddr() net.Addr {
	if f.net == "tcp" {
		return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000}
	}
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000}
}
func (f *fakeWriter) WriteMsg(m *dns.Msg) error   { f.msg = m; return nil }
func (f *fakeWriter) Write(b []byte) (int, error) { return len(b), nil }
func (f *fakeWriter) Close() error                { return nil }
func (f *fakeWriter) TsigStatus() error           { return nil }
func (f *fakeWriter) TsigTimersOnly(bool)         {}
func (f *fakeWriter) Hijack()                     {}

// startUpstream runs a fake public resolver on one UDP+TCP port. It answers A
// with 203.0.113.7 and TXT with "public", TTL 300. Over UDP, the name "big."
// gets a truncated (TC) empty reply, as a real server does for oversize answers.
func startUpstream(t *testing.T) string {
	t.Helper()
	h := dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		q := req.Question[0]
		m := new(dns.Msg)
		m.SetReply(req)
		if q.Name == "big." && w.RemoteAddr().Network() == "udp" {
			m.Truncated = true
			_ = w.WriteMsg(m)
			return
		}
		hdr := dns.RR_Header{Name: q.Name, Rrtype: q.Qtype, Class: dns.ClassINET, Ttl: 300}
		switch q.Qtype {
		case dns.TypeA:
			m.Answer = append(m.Answer, &dns.A{Hdr: hdr, A: net.IPv4(203, 0, 113, 7)})
		case dns.TypeTXT:
			m.Answer = append(m.Answer, &dns.TXT{Hdr: hdr, Txt: []string{"public"}})
		}
		_ = w.WriteMsg(m)
	})

	// Bind UDP first, then TCP on the same port.
	var pc net.PacketConn
	var ln net.Listener
	for i := 0; i < 20; i++ {
		var err error
		pc, err = net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ln, err = net.Listen("tcp", pc.LocalAddr().String())
		if err == nil {
			break
		}
		pc.Close()
		pc, ln = nil, nil
	}
	if ln == nil {
		t.Fatal("could not bind UDP+TCP on one port")
	}
	udp := &dns.Server{PacketConn: pc, Handler: h}
	tcp := &dns.Server{Listener: ln, Handler: h}
	go udp.ActivateAndServe()
	go tcp.ActivateAndServe()
	t.Cleanup(func() { _ = udp.Shutdown(); _ = tcp.Shutdown() })
	return pc.LocalAddr().String()
}

// upTarget returns a health target with something listening on it.
func upTarget(t *testing.T) health.Target {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return health.Target{IP: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port}
}

// downTarget returns a health target with nothing listening on it.
func downTarget(t *testing.T) health.Target {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return health.Target{IP: "127.0.0.1", Port: port}
}

// newServingResolver builds a Resolver whose checker has finished probing ts.
func newServingResolver(t *testing.T, upstream string, entries []config.Entry, ts ...health.Target) *Resolver {
	t.Helper()
	ck := health.New(500*time.Millisecond, 1)
	ck.SetTargets(ts)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go ck.Run(time.Hour, stop) // probes once immediately
	deadline := time.Now().Add(3 * time.Second)
	for _, tg := range ts {
		want := tg.IP == "127.0.0.1" && isListening(tg)
		for ck.Up(tg) != want && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	return New(&config.Config{TTL: 1, Entries: entries}, ck, []string{upstream})
}

func isListening(tg health.Target) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(tg.IP, strconv.Itoa(tg.Port)), 200*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func query(r *Resolver, network, name string, qtype uint16) *dns.Msg {
	req := new(dns.Msg)
	req.SetQuestion(dns.Fqdn(name), qtype)
	w := &fakeWriter{net: network}
	r.ServeDNS(w, req)
	return w.msg
}

func TestServeDNS(t *testing.T) {
	up := startUpstream(t)
	lan := upTarget(t)
	dead := downTarget(t)
	entries := []config.Entry{
		{Pattern: "*.corp.io", Target: "127.0.0.1", Port: lan.Port},
		{Pattern: "*.down.io", Target: "127.0.0.1", Port: dead.Port},
	}
	r := newServingResolver(t, up, entries, lan, dead)

	t.Run("A in LAN mode answers internal target", func(t *testing.T) {
		m := query(r, "udp", "app.corp.io", dns.TypeA)
		if len(m.Answer) != 1 || !m.Authoritative {
			t.Fatalf("answer = %v (aa=%v)", m.Answer, m.Authoritative)
		}
		a := m.Answer[0].(*dns.A)
		if !a.A.Equal(net.IPv4(127, 0, 0, 1)) || a.Hdr.Ttl != 1 {
			t.Errorf("A = %v ttl %d, want 127.0.0.1 ttl 1", a.A, a.Hdr.Ttl)
		}
	})
	t.Run("AAAA in LAN mode is NODATA", func(t *testing.T) {
		m := query(r, "udp", "app.corp.io", dns.TypeAAAA)
		if m.Rcode != dns.RcodeSuccess || len(m.Answer) != 0 {
			t.Errorf("rcode=%d answer=%v, want NOERROR empty", m.Rcode, m.Answer)
		}
	})
	t.Run("other qtype is forwarded with TTL clamped", func(t *testing.T) {
		m := query(r, "udp", "app.corp.io", dns.TypeTXT)
		if len(m.Answer) != 1 || m.Answer[0].(*dns.TXT).Txt[0] != "public" {
			t.Fatalf("answer = %v, want forwarded TXT", m.Answer)
		}
		if ttl := m.Answer[0].Header().Ttl; ttl != 1 {
			t.Errorf("ttl = %d, want clamped to 1", ttl)
		}
	})
	t.Run("down target falls back to upstream", func(t *testing.T) {
		m := query(r, "udp", "app.down.io", dns.TypeA)
		if len(m.Answer) != 1 || !m.Answer[0].(*dns.A).A.Equal(net.IPv4(203, 0, 113, 7)) {
			t.Errorf("answer = %v, want public 203.0.113.7", m.Answer)
		}
	})
	t.Run("unmatched name is forwarded", func(t *testing.T) {
		m := query(r, "udp", "example.org", dns.TypeA)
		if len(m.Answer) != 1 || !m.Answer[0].(*dns.A).A.Equal(net.IPv4(203, 0, 113, 7)) {
			t.Errorf("answer = %v, want public", m.Answer)
		}
	})
	t.Run("disabled routing forwards", func(t *testing.T) {
		r.SetEnabled(false)
		defer r.SetEnabled(true)
		m := query(r, "udp", "app.corp.io", dns.TypeA)
		if len(m.Answer) != 1 || !m.Answer[0].(*dns.A).A.Equal(net.IPv4(203, 0, 113, 7)) {
			t.Errorf("answer = %v, want public", m.Answer)
		}
	})
}

func TestForwardTransport(t *testing.T) {
	up := startUpstream(t)
	r := newServingResolver(t, up, nil)

	// UDP client: truncated answer passes through so the client retries on TCP.
	if m := query(r, "udp", "big", dns.TypeTXT); !m.Truncated {
		t.Errorf("udp client: Truncated=false, want TC passed through")
	}
	// TCP client: forwarded over TCP, full answer.
	m := query(r, "tcp", "big", dns.TypeTXT)
	if m.Truncated || len(m.Answer) != 1 {
		t.Errorf("tcp client: tc=%v answer=%v, want full answer", m.Truncated, m.Answer)
	}
}

func TestForwardAllUpstreamsFailIsServfail(t *testing.T) {
	dead := downTarget(t) // closed port: TCP connect is refused immediately
	r := New(&config.Config{TTL: 1}, health.New(time.Second, 1), []string{net.JoinHostPort(dead.IP, strconv.Itoa(dead.Port))})
	if m := query(r, "tcp", "example.org", dns.TypeA); m.Rcode != dns.RcodeServerFailure {
		t.Errorf("rcode = %d, want SERVFAIL", m.Rcode)
	}
}

func TestClampTTLSkipsOPT(t *testing.T) {
	m := new(dns.Msg)
	m.SetQuestion("a.io.", dns.TypeA)
	m.Answer = append(m.Answer, &dns.A{Hdr: dns.RR_Header{Name: "a.io.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300}, A: net.IPv4(1, 2, 3, 4)})
	m.SetEdns0(1232, true) // DO bit lives in the OPT header's TTL field
	clampTTL(m, 1)
	if ttl := m.Answer[0].Header().Ttl; ttl != 1 {
		t.Errorf("A ttl = %d, want 1", ttl)
	}
	opt := m.IsEdns0()
	if opt == nil || !opt.Do() {
		t.Errorf("OPT DO bit lost after clampTTL")
	}
}
