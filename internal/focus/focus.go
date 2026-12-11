// Package focus exports the journal as FOCUS 1.4 or 1.5 cost and usage data. The views focus_v1_4
// and focus_v1_5, created by the migrations of this package, hold one row per day, caller, model
// and token direction; the exporter streams a range of either as CSV or Parquet.
package focus

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations returns the migrations that create the FOCUS views. They fill the gaps in the
// numbering of the journal's migrations; pass them to journal.Migrate.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}

	return sub
}
