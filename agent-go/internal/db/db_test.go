package db

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func execSQL(t *testing.T, database *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := database.Exec(statement, args...); err != nil {
		t.Fatalf("exec %q: %v", statement, err)
	}
}

func requireUserVersion(t *testing.T, database *sql.DB, want int) {
	t.Helper()
	var version int
	if err := database.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != want {
		t.Errorf("user_version = %d, want %d", version, want)
	}
}

func requireTable(t *testing.T, database *sql.DB, name string) {
	t.Helper()
	var count int
	if err := database.QueryRow(
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("missing table %q", name)
	}
}

func requireFolder(t *testing.T, database *sql.DB, id, wantName string, wantStarred int) {
	t.Helper()
	var name string
	var starred int
	if err := database.QueryRow(
		"SELECT name, starred FROM folders WHERE id = ?", id,
	).Scan(&name, &starred); err != nil {
		t.Fatal(err)
	}
	if name != wantName || starred != wantStarred {
		t.Errorf("folder = (%q, %d), want (%q, %d)", name, starred, wantName, wantStarred)
	}
}

func closeDB(t *testing.T, database *sql.DB) {
	t.Helper()
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenFreshAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "metadata.db")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	requireUserVersion(t, database, 3)
	for _, name := range []string{
		"folders", "files", "file_versions", "shares", "sync_roots",
		"sync_entries", "transfers", "share_config", "storage_settings",
		"audit_log", "users", "user_sessions", "devices", "device_tokens", "pairing_codes",
	} {
		requireTable(t, database, name)
	}

	var journalMode string
	if err := database.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if journalMode != "wal" {
		t.Errorf("journal_mode = %q, want wal", journalMode)
	}
	var foreignKeys int
	if err := database.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 1 {
		t.Errorf("foreign_keys = %d, want 1", foreignKeys)
	}

	// The schema migration adds the starred column with a zero default.
	execSQL(t, database, "INSERT INTO folders (id, name, created_at, updated_at) VALUES (?, ?, ?, ?)",
		"fresh", "Fresh folder", 1, 1)
	requireFolder(t, database, "fresh", "Fresh folder", 0)
	execSQL(t, database, "UPDATE folders SET starred = ? WHERE id = ?", 1, "fresh")
	closeDB(t, database)

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	requireUserVersion(t, reopened, 3)
	requireFolder(t, reopened, "fresh", "Fresh folder", 1)
}

func TestOpenMigratesUnversionedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")

	// A database predating the versioned migration may already have data
	// in folders but not the columns introduced by migrate001Schema.
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	execSQL(t, legacy, `CREATE TABLE folders (
		id TEXT PRIMARY KEY, parent_id TEXT, name TEXT NOT NULL,
		created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, deleted_at INTEGER
	)`)
	execSQL(t, legacy, "INSERT INTO folders (id, name, created_at, updated_at) VALUES (?, ?, ?, ?)",
		"legacy", "Legacy folder", 1, 1)
	requireUserVersion(t, legacy, 0)
	closeDB(t, legacy)

	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	requireUserVersion(t, database, 3)
	requireFolder(t, database, "legacy", "Legacy folder", 0)
	requireTable(t, database, "devices")
	requireTable(t, database, "device_tokens")
	requireTable(t, database, "pairing_codes")
}

func TestOpenMigratesVersion2Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()

	// Build an actual pre-device schema using the first two migrations.
	if err := migrate001Schema(legacy); err != nil {
		t.Fatal(err)
	}
	if err := migrate002Columns(legacy); err != nil {
		t.Fatal(err)
	}
	execSQL(t, legacy, "PRAGMA user_version = 2")
	var count int
	if err := legacy.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'devices'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("version 2 fixture unexpectedly has a devices table")
	}
	execSQL(t, legacy, "INSERT INTO folders (id, name, created_at, updated_at, starred) VALUES (?, ?, ?, ?, ?)",
		"v2", "Existing folder", 1, 1, 1)
	closeDB(t, legacy)

	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	requireUserVersion(t, database, 3)
	requireFolder(t, database, "v2", "Existing folder", 1)
	for _, name := range []string{"devices", "device_tokens", "pairing_codes"} {
		requireTable(t, database, name)
	}

	// Exercise the new schema and verify that reopening at the latest
	// version neither loses data nor reruns destructive migrations.
	execSQL(t, database, "INSERT INTO devices (id, user_id, name, created_at) VALUES (?, ?, ?, ?)",
		"test-device", "test-user", "Test device", 1)
	closeDB(t, database)

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	requireUserVersion(t, reopened, 3)
	requireFolder(t, reopened, "v2", "Existing folder", 1)
	var name string
	if err := reopened.QueryRow("SELECT name FROM devices WHERE id = ?", "test-device").Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Test device" {
		t.Errorf("reopened device name = %q, want Test device", name)
	}
}
