package scripts

import "embed"

// Embedded contains the compiled-in LinkedIn browser extractor scripts.
//
//go:embed *.js
var Embedded embed.FS
