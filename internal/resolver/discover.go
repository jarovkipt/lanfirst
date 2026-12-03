package resolver

import (
	"bufio"
	"net"
	"os/exec"
	"strings"
)

// fallbackUpstreams are used when neither config nor the system names any.
var fallbackUpstreams = []string{"1.1.1.1:53", "8.8.8.8:53"}

// DiscoverUpstreams returns the explicit upstream resolvers to forward to.
//
// If configured is non-empty, those are used (normalised to host:port). Otherwise
// it parses `scutil --dns` for the system's general-purpose nameservers,
// EXCLUDING our own listen address (selfHostPort) so we never forward back into
// ourselves. As a last resort it falls back to public resolvers.
//
// The system's resolvers change with the network (Wi-Fi, VPN), so lanfirstd
// calls this periodically, not only at startup.
func DiscoverUpstreams(selfHostPort string, configured []string) []string {
	if len(configured) > 0 {
		return normalise(configured)
	}

	selfHost, _, _ := net.SplitHostPort(selfHostPort)
	var found []string
	if out, err := exec.Command("scutil", "--dns").Output(); err == nil {
		found = parseScutil(string(out), selfHost)
	}
	if len(found) == 0 {
		return append([]string(nil), fallbackUpstreams...)
	}
	return found
}

// parseScutil extracts nameservers from `scutil --dns` output, in order and
// deduplicated, as "ip:53". Resolver blocks with a "domain" key are skipped:
// those are supplemental resolvers that serve only one domain (VPN split DNS,
// /etc/resolver files including lanfirst's own, mDNS "local"), not general
// upstreams. A "search domain[N]" line is not a "domain" key and does not
// cause a skip. selfHost is excluded so we never forward to ourselves.
func parseScutil(out, selfHost string) []string {
	var found []string
	seen := map[string]struct{}{}

	var block []string
	scoped := false
	flush := func() {
		if !scoped {
			for _, ip := range block {
				if _, dup := seen[ip]; dup {
					continue
				}
				seen[ip] = struct{}{}
				found = append(found, net.JoinHostPort(ip, "53"))
			}
		}
		block, scoped = nil, false
	}

	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "resolver #") || strings.HasPrefix(line, "DNS configuration") {
			flush()
			continue
		}
		// Split on the FIRST colon: IPv6 addresses contain colons themselves.
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch {
		case key == "domain":
			scoped = true
		case strings.HasPrefix(key, "nameserver["):
			if val == "" || val == selfHost || net.ParseIP(val) == nil {
				continue
			}
			block = append(block, val)
		}
	}
	flush()
	return found
}

func normalise(servers []string) []string {
	out := make([]string, 0, len(servers))
	for _, s := range servers {
		if _, _, err := net.SplitHostPort(s); err != nil {
			s = net.JoinHostPort(s, "53")
		}
		out = append(out, s)
	}
	return out
}
