package docs

import _ "embed"

// OpenAPISpec holds the embedded OpenAPI 3.1.0 specification for workey.
//
//go:embed openapi.json
var OpenAPISpec []byte
