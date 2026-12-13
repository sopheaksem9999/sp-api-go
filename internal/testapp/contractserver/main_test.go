package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.laravel.com/config"
)

func TestRefusesProduction(t *testing.T) {
	for _, env := range []string{"production", "Production", " prod "} {
		if err := refuseProduction(env); err == nil {
			t.Fatalf("APP_ENV=%q must be refused", env)
		}
	}
	if err := run([]string{"--port", "18999"}, []string{"APP_ENV=production"}); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("run must refuse production before listening, got %v", err)
	}
	for _, env := range []string{"", "local", "testing"} {
		if err := refuseProduction(env); err != nil {
			t.Fatalf("APP_ENV=%q: %v", env, err)
		}
	}
}

func TestBindsLoopbackOnly(t *testing.T) {
	addr, err := loopbackAddr(8080)
	if err != nil || addr != "127.0.0.1:8080" {
		t.Fatalf("addr = %q, %v", addr, err)
	}
	if _, err := loopbackAddr(0); err == nil {
		t.Fatal("port 0 must be refused")
	}
}

func TestServesTheSeedAndTreatsABearerAsThePrincipal(t *testing.T) {
	env := config.NewEnv(map[string]string{"APP_ENV": "local", "DATABASE_URL": "sqlite::memory:", "SP_API_PREFIX": "api"})
	app, pkg, err := build(env)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := setup(app.Context(context.Background()), pkg); err != nil {
		t.Fatal(err)
	}
	get := func(path, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}
	rec := get("/api/customers?per_page=1000", "Bearer any")
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 200 || len(body.Data) != 6 {
		t.Fatalf("status %d, %d rows, %v", rec.Code, len(body.Data), err)
	}
}
