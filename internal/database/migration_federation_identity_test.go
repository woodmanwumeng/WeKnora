package database

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	sqlitemigrate "github.com/golang-migrate/migrate/v4/database/sqlite3"
	"github.com/stretchr/testify/require"
)

func TestSQLiteMigrationsCreateUserExternalIdentities(t *testing.T) {
	root := sqliteRepoRoot(t)
	chdirAndRestore(t, root)
	path := filepath.Join(t.TempDir(), "identity.db")
	require.NoError(t, RunMigrationsWithOptions("sqlite3://unused", MigrationOptions{SQLiteDBPath: path}))
	db := openSQLiteDB(t, path)

	tableCount := func() int {
		var count int
		row := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='user_external_identities'")
		require.NoError(t, row.Scan(&count))
		return count
	}
	require.Equal(t, 1, tableCount())

	_, err := db.Exec(`INSERT INTO users (id, username, email, password_hash) VALUES ('user-1', 'alice', 'alice@example.com', 'x')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_external_identities (provider, subject, user_id) VALUES ('boxim', '42', 'user-1')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_external_identities (provider, subject, user_id) VALUES ('boxim', '42', 'user-1')`)
	require.ErrorContains(t, err, "UNIQUE constraint failed")

	down, err := os.ReadFile(filepath.Join(root, "migrations/sqlite/000054_user_external_identities.down.sql"))
	require.NoError(t, err)
	driver, err := sqlitemigrate.WithInstance(db, &sqlitemigrate.Config{})
	require.NoError(t, err)
	require.NoError(t, driver.Run(bytes.NewReader(down)))
	require.Equal(t, 0, tableCount())
}
