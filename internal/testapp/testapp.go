// Package testapp builds a fresh application with the package installed.
package testapp

import (
	"testing"

	"go.laravel.com"
	"go.laravel.com/laraveltest"

	spapi "github.com/sopheak/sp-api-go"
)

// New returns a test client over an app with sp-api-go installed.
func New(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	return laraveltest.New(t, laravel.Options{Packages: []laravel.Package{spapi.New()}}, with...)
}
