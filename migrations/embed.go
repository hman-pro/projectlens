// Package migrations embeds the SQL migration chains into the binaries, so a
// migration never reads SQL from the working directory.
package migrations

import (
	"embed"
	"io/fs"
)

//go:embed *.up.sql catalog/*.up.sql
var files embed.FS

// FS holds the repository chain (*.up.sql at the root) and the catalog-only
// chain (catalog/*.up.sql).
var FS fs.FS = files
