// Package api holds the public contract. Run `go generate ./api` after changing openapi.yaml.
package api

import _ "embed"

//go:generate go tool -modfile=../tools/go.mod oapi-codegen -config server.yaml openapi.yaml
//go:generate go tool -modfile=../tools/go.mod oapi-codegen -config client.yaml openapi.yaml
//go:generate go tool -modfile=../tools/go.mod oapi-codegen -config sdk.yaml openapi.yaml

// Document is the OpenAPI source. The server validates requests against it.
//
//go:embed openapi.yaml
var Document []byte
