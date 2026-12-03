package resolver

import (
	"reflect"
	"testing"
)

// scutilSample mirrors real `scutil --dns` output on a Mac with Tailscale, a
// public default resolver, lanfirst's own /etc/resolver file and mDNS.
const scutilSample = `DNS configuration

resolver #1
  search domain[0] : tail1234.ts.net
  nameserver[0] : 100.100.100.100
  nameserver[1] : fd7a:115c:a1e0::53
  if_index : 19 (utun4)
  flags    : Supplemental, Request A records, Request AAAA records
  reach    : 0x00000003 (Reachable,Transient Connection)
  order    : 101200

resolver #2
  nameserver[0] : 1.1.1.1
  nameserver[1] : 8.8.8.8
  flags    : Request A records
  reach    : 0x00000002 (Reachable)
  order    : 5000

resolver #3
  domain   : tail1234.ts.net.
  nameserver[0] : 100.100.100.100
  flags    : Supplemental, Request A records, Request AAAA records
  order    : 101201

resolver #4
  domain   : local
  options  : mdns
  timeout  : 5
  order    : 300000

resolver #5
  domain   : corp.io
  nameserver[0] : 127.0.0.1
  port     : 5354
  flags    : Request A records, Request AAAA records

resolver #6
  domain   : vpn.internal
  nameserver[0] : 10.8.0.1

DNS configuration (for scoped queries)

resolver #1
  search domain[0] : home.lan
  nameserver[0] : 192.168.1.1
  nameserver[1] : fe80::1%en0
  if_index : 14 (en0)
  flags    : Scoped, Request A records
  reach    : 0x00020002 (Reachable,Directly Reachable Address)
`

func TestParseScutil(t *testing.T) {
	got := parseScutil(scutilSample, "127.0.0.1")
	want := []string{
		"100.100.100.100:53",
		"[fd7a:115c:a1e0::53]:53", // IPv6 kept (first-colon split)
		"1.1.1.1:53",
		"8.8.8.8:53",
		"192.168.1.1:53", // scoped default resolver; fe80::1%en0 is unparseable and skipped
	}
	// Excluded: domain-scoped blocks (ts.net, local, corp.io -> 127.0.0.1, vpn.internal).
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseScutil =\n  %v\nwant\n  %v", got, want)
	}
}

func TestParseScutilExcludesSelf(t *testing.T) {
	out := "resolver #1\n  nameserver[0] : 127.0.0.1\n  nameserver[1] : 9.9.9.9\n"
	got := parseScutil(out, "127.0.0.1")
	if want := []string{"9.9.9.9:53"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("parseScutil = %v, want %v", got, want)
	}
}

func TestDiscoverUpstreamsConfigured(t *testing.T) {
	got := DiscoverUpstreams("127.0.0.1:5354", []string{"1.1.1.1", "9.9.9.9:5353"})
	if want := []string{"1.1.1.1:53", "9.9.9.9:5353"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DiscoverUpstreams = %v, want %v", got, want)
	}
}
