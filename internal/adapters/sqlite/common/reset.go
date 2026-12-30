package common

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
)

// ResetUserState is only called with exclusive ownership of the stopped
// instance. Installation policy survives; all user
// content, execution custody, derived projections and delivery queues go.
// Keeping SQLite sequences monotonic prevents old SSE cursors matching new data.
func (s *DB) ResetUserState(ctx context.Context) error {
	keep := map[string]bool{
		"external_threads":             true,
		"permission_website_catalog":   true,
		"permission_website_defaults":  true,
		"permission_website_overrides": true,
		"feed_settings":                true,
		"permission_policy":            true,
		"permission_sites":             true,
		"skill_policies":               true,
	}
	conn, err := s.Pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Cross-domain cyclic references make ordered DELETE insufficient. Never
	// return this temporarily unconstrained connection to the pool. Discarding
	// it also rolls back a failed COMMIT that database/sql has marked done.
	defer conn.Raw(func(any) error { return driver.ErrBadConn })
	if _, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Preserve only the private driver handles required to erase local records.
	if _, err = tx.ExecContext(ctx, "UPDATE external_threads SET session_id=NULL,run_id='',is_bound=0,checkpoint_json=NULL"); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var n string
		if err = rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		if !keep[n] {
			tables = append(tables, n)
		}
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	for _, n := range tables {
		if _, err = tx.ExecContext(ctx, `DELETE FROM "`+strings.ReplaceAll(n, `"`, `""`)+`"`); err != nil {
			return fmt.Errorf("reset table %s: %w", n, err)
		}
	}
	// Installation-wide user decisions and product defaults survive. Discovered
	// sites and session/run grants belong to the erased user's browsing state.
	if _, err = tx.ExecContext(ctx, `DELETE FROM permission_sites WHERE mode IS NULL AND origin NOT IN (SELECT origin FROM permission_website_defaults)`); err != nil {
		return err
	}
	seed, err := Schema.ReadFile("seed.sql")
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, string(seed)); err != nil {
		return err
	}
	check, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	broken := check.Next()
	err = errors.Join(check.Err(), check.Close())
	if err != nil {
		return err
	}
	if broken {
		return errors.New("reset would leave an invalid reference")
	}
	return tx.Commit()
}
