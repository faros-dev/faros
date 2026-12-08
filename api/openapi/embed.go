// Package openapi embeds the generated Swagger spec.
package openapi

import _ "embed"

// Spec is the merged Swagger 2.0 document generated from the protos.
//
//go:embed faros.swagger.json
var Spec []byte
