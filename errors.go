package spapi

import "go.laravel.com/web"

func webErrors(r interface {
	Render(*web.Request, error) *web.Response
}) web.Errors {
	return web.Errors{Render: r.Render}
}
