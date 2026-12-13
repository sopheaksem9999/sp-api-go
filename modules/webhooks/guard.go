package webhooks

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrBlocked is wrapped by every refusal of the SSRF guard.
var ErrBlocked = errors.New("blocked")

// blockedNets are the destinations a webhook must never reach: loopback,
// private, link-local (cloud metadata), CGNAT, documentation, benchmarking,
// multicast, reserved, AS112 (RFC 7534/7535) and the IPv6 tunnelling prefixes
// that embed an IPv4 address.
var blockedNets = mustCIDRs(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
	"192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
	"224.0.0.0/4", "240.0.0.0/4",
	"192.31.196.0/24", "192.175.48.0/24", "2620:4f:8000::/48", "2001:4:112::/48", // AS112
	"::/96", "64:ff9b::/96", "100::/64", "2001:db8::/32", "2002::/16", "fc00::/7", "fe80::/10", "ff00::/8",
)

func mustCIDRs(list ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(list))
	for _, c := range list {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

// IsPublicIP reports whether ip is publicly routable. An IPv4-mapped IPv6
// address is judged as the IPv4 address it carries.
func IsPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

// Guard is the SSRF guard. AllowPrivate (PHP webhooks.allow_private_ips) lifts
// the address checks for local development; the scheme check always applies.
// Resolver and Dial exist for tests; they default to the system's.
type Guard struct {
	AllowPrivate bool
	Resolver     func(ctx context.Context, host string) ([]net.IP, error)
	Dial         func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (g Guard) resolve(ctx context.Context, host string) ([]net.IP, error) {
	if g.Resolver != nil {
		return g.Resolver(ctx, host)
	}
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

func blocked(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBlocked, fmt.Sprintf(format, a...))
}

var reservedSuffixes = []string{".localhost", ".local", ".internal", ".localdomain", ".home.arpa", ".lan"}

// Validate checks a URL: http or https, no credentials, and a host whose every
// resolved address is public. It is called when an endpoint is saved, before a
// delivery, and for every redirect hop.
func (g Guard) Validate(ctx context.Context, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return blocked("not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return blocked("scheme %q is not allowed", u.Scheme)
	}
	if u.User != nil {
		return blocked("credentials in the URL are not allowed")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || strings.Contains(host, "%") {
		return blocked("invalid host")
	}
	if g.AllowPrivate {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if !IsPublicIP(ip) {
			return blocked("address %s is not public", ip)
		}
		return nil
	}
	if host == "localhost" {
		return blocked("host %q is not public", host)
	}
	for _, s := range reservedSuffixes {
		if strings.HasSuffix(host, s) {
			return blocked("host %q is not public", host)
		}
	}
	if numericSpelling(host) {
		return blocked("numeric host %q is not allowed", host)
	}
	ips, err := g.resolve(ctx, host)
	if err != nil || len(ips) == 0 {
		return blocked("host %q does not resolve", host)
	}
	for _, ip := range ips {
		if !IsPublicIP(ip) {
			return blocked("host %q resolves to a non-public address", host)
		}
	}
	return nil
}

// numericSpelling catches 2130706433, 0x7f.0.0.1 and 017700000001: spellings
// the system resolver accepts as an IPv4 address but net.ParseIP does not.
func numericSpelling(host string) bool {
	last := host[strings.LastIndex(host, ".")+1:]
	if last == "" {
		return false
	}
	if strings.HasPrefix(last, "0x") {
		return true
	}
	for _, r := range last {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Transport is an http transport that dials only validated addresses: it
// resolves the name itself, refuses unless every answer is public, then dials
// the IP literal, so a second DNS answer (rebinding) cannot change the target.
// It never uses a proxy.
func (g Guard) Transport() *http.Transport {
	base := &net.Dialer{Timeout: 5 * time.Second}
	dial := g.Dial
	if dial == nil {
		dial = base.DialContext
	}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, blocked("invalid address")
			}
			var ips []net.IP
			if ip := net.ParseIP(host); ip != nil {
				ips = []net.IP{ip}
			} else {
				if ips, err = g.resolve(ctx, host); err != nil || len(ips) == 0 {
					return nil, blocked("host %q does not resolve", host)
				}
			}
			if !g.AllowPrivate {
				for _, ip := range ips {
					if !IsPublicIP(ip) {
						return nil, blocked("host %q resolves to a non-public address", host)
					}
				}
			}
			var last error
			for _, ip := range ips {
				c, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return c, nil
				}
				last = err
			}
			return nil, last
		},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		DisableKeepAlives:     true,
	}
}

// NoRedirects answers a redirect as it is (PHP withoutRedirecting): the 3xx is
// the delivery's result and the Location is never requested.
func NoRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// FollowRedirects follows up to max redirects and re-validates every hop, so a
// public URL cannot bounce a request to 127.0.0.1 or the metadata address.
func (g Guard) FollowRedirects(max int) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > max {
			return fmt.Errorf("stopped after %d redirects", max)
		}
		return g.Validate(req.Context(), req.URL.String())
	}
}
