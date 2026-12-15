// Package skills holds adnek's Agent Skills: one folder per skill with a SKILL.md (YAML frontmatter name and
// description, then the instructions). They are plain skill folders for agents that load skills from disk, and the MCP
// server serves the same files over the Skills extension (internal/mcpserver skills.go).
package skills

import "embed"

// FS holds every skill folder.
//
//go:embed */SKILL.md
var FS embed.FS
