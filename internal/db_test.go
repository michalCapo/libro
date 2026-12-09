package libro

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDatabaseFilesArePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("LIBRO_INSTANCE", "private-test")
	old := db
	t.Cleanup(func() { CloseDB(); db = old })
	InitDB()
	dbPath := dbFilePath()
	dir := filepath.Dir(dbPath)
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("data folder: %v %v", info, err)
	}
	for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", filepath.Base(path), info, err)
		}
	}
	copied := filepath.Join(dir, "copy.db")
	if err := copyFile(dbPath, copied); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(copied); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("copy: %v %v", info, err)
	}
}

func TestForeignKeysOnEveryConnection(t *testing.T) {
	pool, err := sql.Open("sqlite", dbDSN(filepath.Join(t.TempDir(), "libro.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pool.Close() }()
	if _, err := pool.Exec("CREATE TABLE parent (id INTEGER PRIMARY KEY); CREATE TABLE child (parent_id INTEGER REFERENCES parent(id))"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// Hold the first connection so the insert runs on a second one.
	first, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	second, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	for name, conn := range map[string]*sql.Conn{"first": first, "second": second} {
		var on int
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on); err != nil || on != 1 {
			t.Errorf("%s connection: foreign_keys = %d, %v", name, on, err)
		}
	}
	if _, err := second.ExecContext(ctx, "INSERT INTO child (parent_id) VALUES (42)"); err == nil {
		t.Error("second connection accepted a child without its parent")
	}
}
