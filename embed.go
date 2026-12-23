// Package neil embeds the portable harness integrations shipped with the CLI.
package neil

import _ "embed"

// PiExtension is the source of the global Pi extension installed by
// `neil install pi`.
//
//go:embed integrations/pi/neil.ts
var PiExtension []byte

// Skill is the portable Agent Skills integration installed by
// `neil install skill`.
//
//go:embed skills/neil/SKILL.md
var Skill []byte
