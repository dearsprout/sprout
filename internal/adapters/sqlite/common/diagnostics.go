package common

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
)

func readOnlyDatabase(path string) (*sql.DB, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("database must be a regular file")
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	return db, nil
}

// FileVersion reads the committed version, including any uncheckpointed WAL.
func FileVersion(ctx context.Context, path string) (int, error) {
	db, err := readOnlyDatabase(path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var version int
	err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	return version, err
}

// CheckFile never creates a database or runs migrations.
func CheckFile(ctx context.Context, path string) error {
	db, err := readOnlyDatabase(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var version int
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < SchemaVersion && migrationSteps()[version] != nil {
		return fmt.Errorf("数据库版本为 %d，请运行 sprout migrate 升级到 %d", version, SchemaVersion)
	}
	if version != SchemaVersion {
		return schemaMismatch(version, SchemaVersion)
	}
	var integrity string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("database integrity check failed")
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("database foreign key check failed")
	}
	return rows.Err()
}
