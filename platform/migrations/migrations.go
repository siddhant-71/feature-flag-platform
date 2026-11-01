// Package migrations holds the SQL scripts that create the database tables.
// They are embedded into the binary so the API can apply them on startup.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
