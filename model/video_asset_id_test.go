package model

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestNewVideoAssetIDUsesVolcArkFormat(t *testing.T) {
	pattern := regexp.MustCompile(`^asset-[0-9]{14}-[a-z0-9]{5}$`)
	assert.Regexp(t, pattern, NewVideoAssetID())
}

func TestIsVideoAssetPublicIDConflictMatchesOnlyPublicIDConstraint(t *testing.T) {
	testDB, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, testDB.Exec(`
		CREATE TABLE video_assets (
			public_asset_id TEXT UNIQUE,
			token_id INTEGER,
			idempotency_key TEXT,
			UNIQUE(token_id, idempotency_key)
		)
	`).Error)
	require.NoError(t, testDB.Exec("INSERT INTO video_assets(public_asset_id, token_id, idempotency_key) VALUES (?, ?, ?)", "asset-existing", 1, "key-one").Error)
	sqlitePublicIDErr := testDB.Exec("INSERT INTO video_assets(public_asset_id, token_id, idempotency_key) VALUES (?, ?, ?)", "asset-existing", 2, "key-two").Error
	require.Error(t, sqlitePublicIDErr)
	sqliteIdempotencyErr := testDB.Exec("INSERT INTO video_assets(public_asset_id, token_id, idempotency_key) VALUES (?, ?, ?)", "asset-other", 1, "key-one").Error
	require.Error(t, sqliteIdempotencyErr)

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "mysql public id",
			err:  &mysql.MySQLError{Number: 1062, Message: "Duplicate entry for key 'video_assets.idx_video_assets_public_asset_id'"},
			want: true,
		},
		{
			name: "mysql idempotency key",
			err:  &mysql.MySQLError{Number: 1062, Message: "Duplicate entry for key 'video_assets.idx_video_assets_token_idem'"},
		},
		{
			name: "postgres public id",
			err:  &pgconn.PgError{Code: "23505", ConstraintName: "idx_video_assets_public_asset_id"},
			want: true,
		},
		{
			name: "postgres idempotency key",
			err:  &pgconn.PgError{Code: "23505", ConstraintName: "idx_video_assets_token_idem"},
		},
		{
			name: "sqlite public id",
			err:  sqlitePublicIDErr,
			want: true,
		},
		{
			name: "sqlite idempotency key",
			err:  sqliteIdempotencyErr,
		},
		{name: "wrapped public id", err: fmt.Errorf("insert asset: %w", &pgconn.PgError{Code: "23505", ConstraintName: "idx_video_assets_public_asset_id"}), want: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, IsVideoAssetPublicIDConflict(test.err))
		})
	}
}
