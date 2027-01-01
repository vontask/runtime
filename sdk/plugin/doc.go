// Package plugin is the experimental Go SDK for Runtime plugin backends. It is
// experimental and carries no compatibility guarantee; the ABI, types and
// behaviour may change in any release.
//
// A backend is a WASI preview 1 reactor built with
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
//
// Register handlers and call RunApp from an init function because a Go
// c-shared reactor initialises packages without calling main. A minimal guest:
//
//	package main
//
//	import (
//		"context"
//		"encoding/json"
//
//		"github.com/vontask/runtime/sdk/plugin"
//	)
//
//	var app = plugin.NewApp(plugin.Options{})
//
//	func init() {
//		plugin.RunApp(app)
//
//		app.HandleHTTP("GET", "/status/{name}", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
//			_ = c.Log().Info("status requested")
//			body, _ := json.Marshal(map[string]string{"name": request.Params["name"]})
//
//			return plugin.HTTPResponse{Status: 200, Headers: map[string][]string{"Content-Type": {"application/json"}}, Body: body}, nil
//		})
//
//		app.OnEvent("deployment.finished", func(c *plugin.Context, event plugin.Event) error {
//			return c.Log().Info("deployment finished")
//		})
//	}
//
//	func main() {}
//
// Native tests invoke the same application with HandleRequest and a FakeHost:
//
//	host := plugin.NewFakeHost()
//	app := plugin.NewApp(plugin.Options{Host: host})
//
//	response := app.HandleRequest(context.Background(), plugin.Request{Type: plugin.TypeHTTP, Payload: body})
package plugin
