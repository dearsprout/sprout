package common

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"syscall"
)

type ArtifactFiles interface {
	Put(kind string, content []byte) ([]byte, error)
	Open(kind string, sum []byte, size int) (io.ReadSeekCloser, error)
	Remove(kind string, sum []byte) error
	Sweep(live func([]byte) (bool, error)) error
}

func (tx *Tx) StoreFile(kind string, body []byte) ([]byte, error) {
	if tx.Files == nil {
		return nil, errors.New("artifact storage unavailable")
	}
	sum, err := tx.Files.Put(kind, body)
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return nil, fmt.Errorf("产物目录磁盘空间不足，请释放空间后重试: %w", err)
	}
	return sum, err
}

type removedFile struct {
	kind string
	sum  []byte
}

// Defer unlink until the deletion commits, including session purges.
func (tx *Tx) ReleaseFiles(ctx context.Context, session, id string) error {
	rows, err := tx.QueryContext(ctx, `SELECT media_type,unhex(content_sha256) FROM artifacts WHERE session_id=? AND (?='' OR artifact_id=?) AND deleted_at IS NULL AND content_sha256 IS NOT NULL`, session, id, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var file removedFile
		if err := rows.Scan(&file.kind, &file.sum); err != nil {
			return err
		}
		tx.removed = append(tx.removed, file)
	}
	return rows.Err()
}

func (tx *Tx) hasFile(ctx context.Context, sum []byte) (bool, error) {
	var live bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM artifacts WHERE content_sha256=? AND deleted_at IS NULL)", SHA256Bind(sum)).Scan(&live)
	return live, err
}

// Take the same writer reservation as Put so no new reference can race unlink.
func (s *DB) releaseFiles(ctx context.Context, conn *sql.Conn, files []removedFile) {
	// A failed cleanup leaves only an orphan for the next startup sweep.
	_ = s.transactionOn(ctx, conn, nil, func(tx *Tx) error {
		for _, file := range files {
			live, err := tx.hasFile(ctx, file.sum)
			if err != nil {
				return err
			}
			if !live && tx.Files != nil {
				if err := tx.Files.Remove(file.kind, file.sum); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
