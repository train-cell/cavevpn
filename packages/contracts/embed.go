// Package contractschemas embeds the message schemas, so the agent validates
// requests against the same files the app is built from.
package contractschemas

import "embed"

//go:embed v1/*.json
var V1 embed.FS
