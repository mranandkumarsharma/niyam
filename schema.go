// Package niyam holds files shared by the Go pipeline and the Cloudflare
// Worker, embedded so the binary needs nothing beside it.
package niyam

import "embed"

// Schema holds the SQL migrations, applied in file-name order. The same files
// are the D1 migrations for the Worker (see worker/wrangler.toml).
//
//go:embed schema/*.sql
var Schema embed.FS
