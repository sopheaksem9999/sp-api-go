package mcp

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"go.laravel.com/rate"

	"github.com/sopheaksem9999/sp-api-go/modules/mcp/protocol"
)

// schemaFailureKey is the one counter of failed schema token attempts: the
// endpoint is a shared secret, so the lockout is global, not per address.
const schemaFailureKey = "sp-api:mcp-schema-failures"

// SchemaHandler serves POST /mcp/schema: the schema tools behind the
// SP_API_MCP_TOKEN bearer token. No principal is needed or used, and no data
// tool is reachable.
func (s *Server) SchemaHandler() http.Handler {
	d := s.Dispatcher(true)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.originOK(r) {
			writeRPC(w, http.StatusForbidden, protocol.ServerError, "Origin not allowed")
			return
		}
		ctx := r.Context()
		limit := rate.PerMinute(max(s.Settings.SchemaFailureLimit, 1))
		if s.Settings.SchemaFailureLimit > 0 {
			if _, err := rate.Check(ctx, schemaFailureKey, limit); err != nil {
				var over *rate.TooManyAttemptsError
				if errors.As(err, &over) {
					out := protocol.Quick(http.StatusTooManyRequests, protocol.ServerError, "Too many failed attempts. Try again later.")
					out.RetryAfter = int(over.RetryAfter.Seconds()) + 1
					write(w, out)
					return
				}
				slog.ErrorContext(ctx, "sp-api: mcp schema throttle failed", "error", err)
				writeRPC(w, http.StatusInternalServerError, protocol.InternalError, "Internal error")
				return
			}
		}
		if !s.Settings.VerifySchemaToken(bearer(r)) {
			if s.Settings.SchemaFailureLimit > 0 {
				if err := rate.Hit(ctx, schemaFailureKey, limit); err != nil {
					slog.ErrorContext(ctx, "sp-api: mcp schema throttle failed", "error", err)
				}
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeRPC(w, http.StatusUnauthorized, protocol.Unauthenticated, "Invalid MCP token")
			return
		}
		s.serve(w, r, d)
	})
}

// DataHandler serves POST /mcp and POST /mcp/message: the data tools as the
// authenticated caller of the request.
func (s *Server) DataHandler() http.Handler {
	d := s.Dispatcher(false)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.originOK(r) {
			writeRPC(w, http.StatusForbidden, protocol.ServerError, "Origin not allowed")
			return
		}
		if _, ok := s.Gate.Principal(r.Context()); !ok {
			w.Header().Set("WWW-Authenticate", s.Settings.OAuth.unauthenticatedChallenge())
			writeRPC(w, http.StatusUnauthorized, protocol.Unauthenticated, "Unauthenticated")
			return
		}
		if s.refuseMissingScope(w, r) {
			return
		}
		s.serve(w, r, d)
	})
}

// serve checks the content type, reads the bounded body and answers it.
func (s *Server) serve(w http.ResponseWriter, r *http.Request, d protocol.Dispatcher) {
	if !isJSON(r) {
		writeRPC(w, http.StatusUnsupportedMediaType, protocol.InvalidRequest, "Content-Type must be application/json")
		return
	}
	max := int64(s.Settings.MaxBody)
	if r.ContentLength > max {
		writeRPC(w, http.StatusRequestEntityTooLarge, protocol.InvalidRequest, "Request body too large")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil {
		writeRPC(w, http.StatusBadRequest, protocol.ParseError, "Parse error")
		return
	}
	if int64(len(body)) > max {
		writeRPC(w, http.StatusRequestEntityTooLarge, protocol.InvalidRequest, "Request body too large")
		return
	}
	write(w, d.Serve(r.Context(), body))
}

func (s *Server) originOK(r *http.Request) bool {
	origins, present := r.Header["Origin"]
	origin := ""
	if present && len(origins) > 0 {
		origin = origins[0]
	}
	return s.Settings.OriginAllowed(origin, r.Host, present)
}

func isJSON(r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && strings.EqualFold(media, "application/json")
}

func bearer(r *http.Request) string {
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func writeRPC(w http.ResponseWriter, status, code int, message string) {
	write(w, protocol.Quick(status, code, message))
}

// write sends an outcome: JSON-RPC, never the REST envelope, and never cached
// or sniffed.
func write(w http.ResponseWriter, out protocol.Outcome) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if out.RetryAfter > 0 {
		h.Set("Retry-After", strconv.Itoa(out.RetryAfter))
	}
	if out.Body == nil {
		w.WriteHeader(out.Status)
		return
	}
	h.Set("Content-Type", "application/json")
	w.WriteHeader(out.Status)
	_ = json.NewEncoder(w).Encode(out.Body)
}
