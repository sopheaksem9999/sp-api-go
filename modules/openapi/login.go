package openapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/modules/webhooks"
)

// Login is the helper behind `POST /api-docs/auth/login` (PHP routes/web.php):
// it signs in against the host's own login endpoint and hands the token back to
// the docs page. It is stateless, so logout only tells the page to forget the
// token.
//
// The request is a server-side call to a URL built from client input, so it goes
// through the webhook SSRF transport: an address that is not public is refused
// unless AllowPrivate (development) says otherwise.
type Login struct {
	// Endpoint is the host's login path (PHP api_docs.login_api).
	Endpoint string
	// TokenKey names the token field of the answer (default access_token).
	TokenKey string
	// Email pins the one username that may sign in (PHP api_docs.email).
	Email string
	// AppURL is the application URL; the client may only name that host. Empty
	// follows the request's own origin.
	AppURL string
	// AllowPrivate lets the call reach loopback and private addresses.
	AllowPrivate bool
	// Client overrides the HTTP client (tests).
	Client *http.Client
}

func (l Login) tokenKey() string {
	if l.TokenKey == "" {
		return "access_token"
	}
	return l.TokenKey
}

func (l Login) client() *http.Client {
	if l.Client != nil {
		return l.Client
	}
	return &http.Client{
		Transport:     webhooks.Guard{AllowPrivate: l.AllowPrivate}.Transport(),
		Timeout:       15 * time.Second,
		CheckRedirect: webhooks.NoRedirects,
	}
}

func message(status int, text string) *web.Response {
	return jsonStatus(status, map[string]any{"message": text})
}

// Handle answers the login call.
func (l Login) Handle(r *web.Request) *web.Response {
	endpoint := strings.TrimSpace(l.Endpoint)
	if endpoint == "" {
		return message(http.StatusUnprocessableEntity, "Login endpoint is required")
	}
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Endpoint string `json:"endpoint"`
	}
	if raw, err := r.PeekBody(1); err == nil && len(raw) > 0 {
		var generic map[string]any
		if err := r.JSONInto(&generic); err == nil {
			input.Username, _ = generic["username"].(string)
			input.Password, _ = generic["password"].(string)
			input.Endpoint, _ = generic["endpoint"].(string)
		}
	}
	username := input.Username
	if required := strings.TrimSpace(l.Email); required != "" {
		if !strings.EqualFold(username, required) {
			return message(http.StatusUnauthorized, "Unauthorized")
		}
		username = required
	}

	base := strings.TrimRight(l.AppURL, "/")
	if base == "" {
		base = r.Root()
	}
	appHost := hostOf(base)
	if client := strings.TrimSpace(input.Endpoint); client != "" {
		if isAbsolute(client) && !strings.EqualFold(hostOf(client), appHost) {
			return message(http.StatusUnprocessableEntity, "Custom login endpoint is not allowed")
		}
		endpoint = client
	}
	if !isAbsolute(endpoint) {
		endpoint = base + "/" + strings.TrimLeft(endpoint, "/")
	}

	payload, _ := json.Marshal(map[string]string{"email": username, "username": username, "password": input.Password})
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return message(http.StatusUnprocessableEntity, "Login endpoint is not allowed")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	res, err := l.client().Do(req)
	if err != nil {
		if errors.Is(err, webhooks.ErrBlocked) {
			return message(http.StatusUnprocessableEntity, "Login endpoint is not allowed")
		}
		return message(http.StatusBadGateway, "Login endpoint is unreachable")
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var decoded any
	_ = json.Unmarshal(raw, &decoded)
	obj, _ := decoded.(map[string]any)

	token := findToken(decoded, l.tokenKey())
	if res.StatusCode < 200 || res.StatusCode >= 300 || token == "" {
		status := res.StatusCode
		if status < 400 {
			status = http.StatusUnauthorized
		}
		text := "Login failed"
		for _, k := range []string{"message", "error"} {
			if s, ok := obj[k].(string); ok && s != "" {
				text = truncate(s, 200)
				break
			}
		}
		return message(status, text)
	}
	tokenType := "Bearer"
	if s, ok := obj["token_type"].(string); ok && s != "" {
		tokenType = truncate(s, 32)
	}
	return jsonStatus(http.StatusOK, map[string]any{"access_token": token, "token_type": tokenType})
}

// findToken is PHP's breadth-first search of the answer for the token key.
func findToken(root any, key string) string {
	queue := []any{root}
	for guard := 0; len(queue) > 0 && guard < 200; guard++ {
		cur := queue[0]
		queue = queue[1:]
		switch x := cur.(type) {
		case map[string]any:
			if s, ok := x[key].(string); ok && s != "" {
				return s
			}
			for _, v := range x {
				switch v.(type) {
				case map[string]any, []any:
					queue = append(queue, v)
				}
			}
		case []any:
			for _, v := range x {
				switch v.(type) {
				case map[string]any, []any:
					queue = append(queue, v)
				}
			}
		}
	}
	return ""
}

func isAbsolute(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

func hostOf(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
