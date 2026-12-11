// Package focus exports the journal as FOCUS 1.4 cost and usage data. The view focus_v1_4, created
// by the migration of this package, holds one row per day, caller, model and token direction; the
// exporter streams a range of it as CSV or Parquet.
package focus

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations returns the migration that creates the view focus_v1_4. It continues the numbering of
// the journal's migrations; pass it to journal.Migrate.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}

	return sub
}
