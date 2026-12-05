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
	// user_external_identities ships in the SynLink migration set, tracked in
	// its own version table and only applied when federation is enabled.
	require.NoError(t, RunSynlinkMigrations("sqlite3://unused", MigrationOptions{SQLiteDBPath: path}))
	// Re-running is idempotent: a dedicated version table plus IF NOT EXISTS.
	require.NoError(t, RunSynlinkMigrations("sqlite3://unused", MigrationOptions{SQLiteDBPath: path}))
	db := openSQLiteDB(t, path)

	tableCount := func() int {
		var count int
		row := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='user_external_identities'")
		require.NoError(t, row.Scan(&count))
		return count
	}
	require.Equal(t, 1, tableCount())

	var synlinkTables int
	require.NoError(t, db.QueryRow(
		"SELECT count(*) FROM sqlite_master WHERE type='table' AND name='synlink_schema_migrations'",
	).Scan(&synlinkTables))
	require.Equal(t, 1, synlinkTables)

	_, err := db.Exec(`INSERT INTO users (id, username, email, password_hash) VALUES ('user-1', 'alice', 'alice@example.com', 'x')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_external_identities (provider, subject, user_id) VALUES ('boxim', '42', 'user-1')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_external_identities (provider, subject, user_id) VALUES ('boxim', '42', 'user-1')`)
	require.ErrorContains(t, err, "UNIQUE constraint failed")

	down, err := os.ReadFile(filepath.Join(root, "migrations/synlink/sqlite/000001_user_external_identities.down.sql"))
	require.NoError(t, err)
	driver, err := sqlitemigrate.WithInstance(db, &sqlitemigrate.Config{})
	require.NoError(t, err)
	require.NoError(t, driver.Run(bytes.NewReader(down)))
	require.Equal(t, 0, tableCount())
}

func TestSQLiteSynlinkMigrationsCreateTenantBotProfiles(t *testing.T) {
	root := sqliteRepoRoot(t)
	chdirAndRestore(t, root)
	path := filepath.Join(t.TempDir(), "bot-profiles.db")
	require.NoError(t, RunMigrationsWithOptions("sqlite3://unused", MigrationOptions{SQLiteDBPath: path}))
	require.NoError(t, RunSynlinkMigrations("sqlite3://unused", MigrationOptions{SQLiteDBPath: path}))
	db := openSQLiteDB(t, path)

	insert := `INSERT INTO tenant_bot_profiles (tenant_id, handle, display_name, coordinator_agent_id) VALUES (?, ?, ?, ?)`
	_, err := db.Exec(insert, 1, "bot.weather", "天气助手", "agent-1")
	require.NoError(t, err)
	_, err = db.Exec(insert, 2, "bot.weather", "另一个", "agent-2")
	require.ErrorContains(t, err, "UNIQUE constraint failed")

	var enabled bool
	require.NoError(t, db.QueryRow(`SELECT enabled FROM tenant_bot_profiles WHERE tenant_id = 1`).Scan(&enabled))
	require.True(t, enabled)
}
