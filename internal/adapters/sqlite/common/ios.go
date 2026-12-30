package common

import "context"

const hasIOSInstallation = "SELECT EXISTS(SELECT 1 FROM ios_installations)"

func (s *DB) HasIOSInstallation(ctx context.Context) (bool, error) {
	var found bool
	err := s.Pool.QueryRowContext(ctx, hasIOSInstallation).Scan(&found)
	return found, err
}

func (tx *Tx) HasIOSInstallation(ctx context.Context) (bool, error) {
	var found bool
	err := tx.QueryRowContext(ctx, hasIOSInstallation).Scan(&found)
	return found, err
}
