// Package packs embeds provider operation packs into the binary.
package packs

import "embed"

// Embedded contains all embedded provider packs.
//
//go:embed linkedin/*
var Embedded embed.FS
