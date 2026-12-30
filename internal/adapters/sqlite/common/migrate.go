package common

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
)

// A migration advances its source version by one in the caller's transaction.
type migration func(context.Context, *Tx) error

func migrationSteps() map[int]migration {
	return map[int]migration{57: migrate58, 58: migrate59}
}

func (s *DB) Migrate(ctx context.Context) error {
	return s.migrate(ctx, SchemaVersion, migrationSteps())
}

func schemaMismatch(version, latest int) error {
	if version < latest {
		return fmt.Errorf("数据库版本过旧，无法直接升级（当前 %d，程序要求 %d）", version, latest)
	}
	return fmt.Errorf("数据库版本 %d 高于程序支持的版本 %d，请更新程序", version, latest)
}

func (s *DB) migrate(ctx context.Context, latest int, steps map[int]migration) error {
	conn, err := s.Pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// SQLite only accepts changes to foreign_keys outside a transaction.
	// This preflight selects the connection mode. Only the locked read below
	// determines which steps run.
	version, err := ScanScalar[int](conn.QueryRowContext(ctx, "PRAGMA user_version"))
	if err != nil {
		return err
	}
	if version > 0 && version < latest {
		defer conn.Raw(func(any) error { return driver.ErrBadConn })
		if _, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
			return err
		}
	}
	return s.transactionOn(ctx, conn, nil, func(tx *Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		switch {
		case version > latest:
			return schemaMismatch(version, latest)
		case version == 0:
			var used bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*')").Scan(&used); err != nil {
				return err
			}
			if used {
				return fmt.Errorf("非空数据库缺少版本号，拒绝初始化：%w", schemaMismatch(version, latest))
			}
			if err := install(ctx, tx); err != nil {
				return err
			}
		case version < latest:
			for from := version; from < latest; from++ {
				step := steps[from]
				if step == nil {
					return schemaMismatch(version, latest)
				}
				if err := step(ctx, tx); err != nil {
					return fmt.Errorf("SQLite schema %d → %d: %w", from, from+1, err)
				}
			}
		}
		if version != latest {
			if err := verifyRunCounts(ctx, tx); err != nil {
				return err
			}
			var bad int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&bad); err != nil {
				return err
			}
			if bad != 0 {
				return fmt.Errorf("schema migration: %d foreign key violations", bad)
			}
			var result string
			if err := tx.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
				return err
			}
			if result != "ok" {
				return errors.New("schema migration: integrity check failed")
			}
		}
		// A migration may have replaced a referenced artifact. Keep its original
		// bytes through COMMIT. The post-commit release checks for other owners.
		if tx.Files != nil && len(tx.removed) == 0 {
			if err := tx.Files.Sweep(func(sum []byte) (bool, error) { return tx.hasFile(ctx, sum) }); err != nil {
				return fmt.Errorf("clean artifact directory: %w", err)
			}
		}
		if version != latest {
			_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", latest))
			return err
		}
		return nil
	})
}

func install(ctx context.Context, tx *Tx) error {
	for _, file := range []string{"schema.sql", "objects.sql", "visibility.sql", "seed.sql"} {
		ddl, err := Schema.ReadFile(file)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, string(ddl)); err != nil {
			return fmt.Errorf("install %s: %w", file, err)
		}
	}
	return nil
}
