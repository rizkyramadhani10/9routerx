// 9RouterX — local patch: legacy Node-9router -> Go schema migration shims.
//
// The Go port declares several tables with a DIFFERENT column set than the
// Node original wrote. `ensureTable` only runs CREATE TABLE IF NOT EXISTS, so a
// database carried over from the Node build keeps the old shape and the later
// additive-column pass dies on it:
//
//	core schema: add column settingsHistory.key:
//	  SQL logic error: Cannot add a NOT NULL column with default value NULL
//
// SQLite cannot ADD a NOT NULL column without a default, so the only correct
// repair is to move the legacy table aside and let the Go definition be
// created. The legacy rows are preserved under a *_node_legacy name — nothing
// is dropped, so an operator can still read the Node-era history by hand.
//
// Only tables whose legacy shape is *known* to be incompatible are listed. The
// rename is idempotent: a second boot finds no legacy table and does nothing.
package db

import (
	"database/sql"
	"fmt"
)

// legacyNodeTables maps a table the Go build owns to a probe that reports
// whether the table currently on disk still has the Node-era shape.
//
// Each entry: {table, nodeOnlyColumn}. When nodeOnlyColumn is present in the
// table and the Go-only column it replaced is absent, the table is legacy.
var legacyNodeTables = []struct {
	table          string
	nodeOnlyColumn string // column that only the Node schema has
	goColumn       string // column the Go schema needs and Node never wrote
}{
	// Node: id TEXT PK, at, actor, reason, snapshot
	// Go:   id INTEGER PK AUTOINCREMENT, key, oldValue, newValue, source, at
	{table: "settingsHistory", nodeOnlyColumn: "snapshot", goColumn: "key"},
}

// MigrateLegacyNodeTables renames any known-incompatible Node-era table out of
// the way so the Go CREATE TABLE can lay down the current shape. It is a no-op
// on a fresh database and on a database already migrated.
func MigrateLegacyNodeTables(db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("legacy migration: nil db")
	}
	for _, lt := range legacyNodeTables {
		exists, err := tableExistsOnDB(db, lt.table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		hasNode, err := columnExists(db, lt.table, lt.nodeOnlyColumn)
		if err != nil {
			return err
		}
		if !hasNode {
			continue // already the Go shape (or a third shape we must not touch)
		}
		hasGo, err := columnExists(db, lt.table, lt.goColumn)
		if err != nil {
			return err
		}
		if hasGo {
			continue // both present: not a plain Node table, leave it alone
		}

		backup := lt.table + "_node_legacy"
		// A previous run may already have parked one legacy copy; keep the
		// older of the two rather than failing the boot over a name clash.
		if clash, err := tableExistsOnDB(db, backup); err != nil {
			return err
		} else if clash {
			backup = fmt.Sprintf("%s_node_legacy_%d", lt.table, 2)
			for n := 3; ; n++ {
				taken, err := tableExistsOnDB(db, backup)
				if err != nil {
					return err
				}
				if !taken {
					break
				}
				backup = fmt.Sprintf("%s_node_legacy_%d", lt.table, n)
			}
		}

		// Rename the table, not the index: the Node build created
		// idx_settings_history_at, and that name must be free for the Go
		// schema to recreate it. SQLite keeps indexes bound to the renamed
		// table, so the index moves with it and the Go CREATE INDEX runs clean.
		if _, err := db.Exec( //nolint:noctx
			fmt.Sprintf("ALTER TABLE %s RENAME TO %s", lt.table, backup),
		); err != nil {
			return fmt.Errorf("legacy migration: park %s as %s: %w", lt.table, backup, err)
		}
	}
	return nil
}

// columnExists reports whether a table carries a column of that name.
func columnExists(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table)) //nolint:noctx
	if err != nil {
		return false, fmt.Errorf("legacy migration: inspect %s: %w", table, err)
	}
	defer rows.Close()
	var (
		cid, notNull, pk int
		name, colType    string
		dflt             sql.NullString
	)
	for rows.Next() {
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, fmt.Errorf("legacy migration: scan %s: %w", table, err)
		}
		if name == column {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("legacy migration: read %s: %w", table, err)
	}
	return false, nil
}
