package webhooks_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sopheaksem9999/sp-api-go/modules/webhooks"
)

func TestIsPublicIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.255.0.9", "10.0.0.1", "172.16.5.5", "172.31.255.255", "192.168.1.1", "169.254.169.254", "0.0.0.0",
		"100.64.0.1", "192.0.0.8", "192.0.2.1", "198.18.0.1", "198.51.100.7", "203.0.113.9", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"192.31.196.1", "192.175.48.1", // AS112
		"::", "::1", "fe80::1", "fc00::1", "fd12:3456::1", "ff02::1", "2001:db8::1", "::ffff:127.0.0.1", "::ffff:10.1.2.3",
		"64:ff9b::7f00:1", "2002:7f00:1::1", "2620:4f:8000::1", "2001:4:112::1",
	}
	for _, s := range blocked {
		if webhooks.IsPublicIP(net.ParseIP(s)) {
			t.Errorf("%s must not be public", s)
		}
	}
	for _, s := range []string{"93.184.216.34", "8.8.8.8", "1.1.1.1", "172.32.0.1", "2606:4700:4700::1111", "::ffff:8.8.8.8"} {
		if !webhooks.IsPublicIP(net.ParseIP(s)) {
			t.Errorf("%s must be public", s)
		}
	}
}

func resolverOf(m map[string][]string) func(context.Context, string) ([]net.IP, error) {
	return func(_ context.Context, host string) ([]net.IP, error) {
		var out []net.IP
		for _, s := range m[host] {
			out = append(out, net.ParseIP(s))
		}
		if out == nil {
			return nil, errors.New("no such host")
		}
		return out, nil
	}
}

func TestValidateRejectsPrivateTargetsAfterDNSResolution(t *testing.T) {
	g := webhooks.Guard{Resolver: resolverOf(map[string][]string{
		"public.example":  {"93.184.216.34"},
		"internal.corp":   {"10.0.0.5"},
		"mixed.example":   {"93.184.216.34", "127.0.0.1"},
		"metadata.attack": {"169.254.169.254"},
		"six.example":     {"2606:4700:4700::1111"},
		"six-loop.attack": {"::1"},
	})}
	ctx := context.Background()
	ok := []string{"https://public.example/hook", "http://public.example:8080/x", "https://93.184.216.34/h", "https://six.example/h", "https://[2606:4700:4700::1111]/h"}
	for _, u := range ok {
		if err := g.Validate(ctx, u); err != nil {
			t.Errorf("%s must pass: %v", u, err)
		}
	}
	bad := []string{
		"https://internal.corp/h", "https://mixed.example/h", "https://metadata.attack/latest", "https://six-loop.attack/",
		"http://127.0.0.1/h", "http://localhost/h", "http://app.localhost/h", "https://db.internal/h", "http://printer.local/h",
		"http://[::1]/h", "http://10.0.0.1/h", "http://169.254.169.254/latest/meta-data", "http://0.0.0.0/",
		"ftp://public.example/h", "file:///etc/passwd", "gopher://public.example/", "https:///nohost", "not a url", "",
		"https://unresolvable.example/h",
		"http://2130706433/", "http://0x7f.0.0.1/", "http://017700000001/", // numeric spellings of 127.0.0.1
		"https://user:pass@127.0.0.1/",
	}
	for _, u := range bad {
		if err := g.Validate(ctx, u); err == nil {
			t.Errorf("%q must be rejected", u)
		}
	}
	// AllowPrivate (PHP webhooks.allow_private_ips) lets private hosts through but never a non-http scheme
	allow := webhooks.Guard{AllowPrivate: true, Resolver: g.Resolver}
	if err := allow.Validate(ctx, "http://127.0.0.1:9/h"); err != nil {
		t.Errorf("AllowPrivate must accept loopback: %v", err)
	}
	if err := allow.Validate(ctx, "file:///etc/passwd"); err == nil {
		t.Error("AllowPrivate must still require http(s)")
	}
}

// listen starts an HTTP server on loopback and returns a guard whose dialer
// connects every validated address to it, so the tests never leave the machine.
func listen(t *testing.T, h http.HandlerFunc, dns map[string][]string) (webhooks.Guard, *httptest.Server, *[]string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var dialed []string
	g := webhooks.Guard{
		Resolver: resolverOf(dns),
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		},
	}
	return g, srv, &dialed
}

func TestTransportDialsOnlyValidatedAddresses(t *testing.T) {
	g, _, dialed := listen(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") },
		map[string][]string{"public.example": {"93.184.216.34"}, "rebind.attack": {"127.0.0.1"}, "mixed.attack": {"93.184.216.34", "10.0.0.1"}})
	client := &http.Client{Transport: g.Transport(), Timeout: 2 * time.Second}

	res, err := client.Get("http://public.example:8080/x")
	if err != nil {
		t.Fatalf("a public name must connect: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "hello" || len(*dialed) != 1 || (*dialed)[0] != "93.184.216.34:8080" {
		t.Fatalf("the dial must be pinned to the resolved IP literal, dialed %v (%q)", *dialed, body)
	}
	before := len(*dialed)
	for _, u := range []string{"http://rebind.attack/x", "http://mixed.attack/x", "http://127.0.0.1:1/x", "http://[::1]:1/x", "http://10.1.1.1/x"} {
		if _, err := client.Get(u); err == nil {
			t.Errorf("%s must be refused at dial time", u)
		}
	}
	if len(*dialed) != before {
		t.Fatalf("a refused target must never be dialed: %v", *dialed)
	}
}

func TestRedirectToLoopbackIsNeverFollowed(t *testing.T) {
	var sawSecret bool
	g, srv, dialed := listen(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/secret" {
			sawSecret = true
		}
		http.Redirect(w, r, "http://127.0.0.1:"+portOf(r)+"/secret", http.StatusFound)
	}, map[string][]string{"public.example": {"93.184.216.34"}})
	_ = srv

	// following: the hop to 127.0.0.1 is re-validated and refused
	follow := &http.Client{Transport: g.Transport(), CheckRedirect: g.FollowRedirects(5), Timeout: 2 * time.Second}
	if _, err := follow.Get("http://public.example/start"); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("a redirect to 127.0.0.1 must be refused, got %v", err)
	}
	if sawSecret {
		t.Fatal("the loopback target was reached")
	}
	// not following (the webhook sender): the 302 is the answer
	plain := &http.Client{Transport: g.Transport(), CheckRedirect: webhooks.NoRedirects, Timeout: 2 * time.Second}
	res, err := plain.Get("http://public.example/start")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound || sawSecret || len(*dialed) != 2 {
		t.Fatalf("status %d, secret reached %v, dials %v", res.StatusCode, sawSecret, *dialed)
	}
	// even a client with no redirect policy cannot reach loopback: the dialer refuses it
	naive := &http.Client{Transport: g.Transport(), Timeout: 2 * time.Second}
	if _, err := naive.Get("http://public.example/start"); err == nil || sawSecret {
		t.Fatalf("the dialer must refuse the redirect target even without a policy: %v", err)
	}
}

func TestFollowRedirectsStopsAtTheLimit(t *testing.T) {
	g, _, _ := listen(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://public.example/again", http.StatusFound)
	}, map[string][]string{"public.example": {"93.184.216.34"}})
	c := &http.Client{Transport: g.Transport(), CheckRedirect: g.FollowRedirects(2), Timeout: 2 * time.Second}
	if _, err := c.Get("http://public.example/start"); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("too many redirects must fail, got %v", err)
	}
}

func portOf(r *http.Request) string {
	_, port, _ := net.SplitHostPort(r.Host)
	return port
}
