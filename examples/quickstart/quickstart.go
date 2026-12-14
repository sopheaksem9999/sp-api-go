// Package quickstart is the code of docs/getting-started.md, kept here so it is
// compiled: its test fails when the guide and this file drift apart.
package quickstart

import (
	laravel "go.laravel.com"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Options lists the package and registers one table.
func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{
			spapi.New(func(r *spapi.Registry) {
				r.RegisterTable(
					schema.NewTable("customers").
						Column("name", schema.TypeText).
						Column("total", schema.TypeNumber).
						Searchable("name").
						SoftDeletes(true),
				)
			}),
		},
	}
}
