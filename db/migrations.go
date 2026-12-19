package db

import (
	"embed"
	"errors"
	"fmt"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

// Migrations bundles all service SQL migrations so binaries and tests can apply them without local SQL files.
//
//go:embed wallet/migrations/*.sql auth/migrations/*.sql transfer/migrations/*.sql notification/migrations/*.sql webhook/migrations/*.sql
var Migrations embed.FS

// MigrateService applies all pending up migrations for service against dsn.
func MigrateService(dsn, service string) error {
	src, err := iofs.New(Migrations, service+"/migrations")
	if err != nil {
		return fmt.Errorf("load embedded migrations for %s: %w", service, err)
	}
	mDSN := strings.TrimSpace(dsn)
	switch {
	case strings.HasPrefix(mDSN, "postgresql://"):
		mDSN = "pgx5://" + strings.TrimPrefix(mDSN, "postgresql://")
	case strings.HasPrefix(mDSN, "postgres://"):
		mDSN = "pgx5://" + strings.TrimPrefix(mDSN, "postgres://")
	}

	m, err := migrate.NewWithSourceInstance("iofs", src, mDSN)
	if err != nil {
		return fmt.Errorf("init migrate (%s): %w", service, err)
	}
	defer func() { _, _ = m.Close() }()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up (%s): %w", service, err)
	}
	return nil
}
