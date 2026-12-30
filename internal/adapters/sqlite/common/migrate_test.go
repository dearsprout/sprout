package common

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSchemaStepsAreAtomic(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "upgrade.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Pool.ExecContext(ctx, "DELETE FROM feed_posts WHERE post_id='intro-welcome'; UPDATE user_settings SET revision=7"); err != nil {
		t.Fatal(err)
	}
	check := func(version, revision, tables int) {
		t.Helper()
		var ok bool
		err := db.Pool.QueryRowContext(ctx, `SELECT user_version=? AND foreign_keys=1
 AND (SELECT revision FROM user_settings)=?
 AND (SELECT count(*) FROM sqlite_schema WHERE name='upgrade_probe')=?
 AND NOT EXISTS(SELECT 1 FROM feed_posts WHERE post_id='intro-welcome')
 FROM pragma_user_version, pragma_foreign_keys`, version, revision, tables).Scan(&ok)
		if err != nil || !ok {
			t.Fatal("unexpected schema, seed or data after migration", err)
		}
	}
	if err = db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	check(SchemaVersion, 7, 0)
	abort := errors.New("stop after writing")
	sqlStep := func(query string) migration {
		return func(ctx context.Context, tx *Tx) error {
			_, err := tx.ExecContext(ctx, query)
			return err
		}
	}
	steps := map[int]migration{
		SchemaVersion:     sqlStep("CREATE TABLE upgrade_probe (id INTEGER PRIMARY KEY CHECK(id > 0)); UPDATE user_settings SET revision=8"),
		SchemaVersion + 1: func(context.Context, *Tx) error { return abort },
	}
	if err := db.migrate(ctx, SchemaVersion+2, steps); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	check(SchemaVersion, 7, 0)
	for _, tc := range []struct {
		step migration
		want string
	}{
		{nil, "版本过旧"},
		{sqlStep(`INSERT INTO work_items(work_id,kind,status,agent_id,acceptance_seq) VALUES('probe','chat','running','probe',1);
			INSERT INTO work_executions(work_id) VALUES('probe');
			INSERT INTO run_cursors VALUES('probe','probe',1,'{"ItemSeq":1}')`), "incomplete run log"},
		{sqlStep(`CREATE TABLE child (ref INTEGER REFERENCES upgrade_probe(id) DEFERRABLE INITIALLY DEFERRED);
			INSERT INTO child VALUES(1)`), "foreign key violations"},
		{sqlStep(`PRAGMA ignore_check_constraints=ON; INSERT INTO upgrade_probe VALUES(-1);
			PRAGMA ignore_check_constraints=OFF`), "integrity check failed"},
	} {
		steps[SchemaVersion+1] = tc.step
		if err := db.migrate(ctx, SchemaVersion+2, steps); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("expected %q, got %v", tc.want, err)
		}
		check(SchemaVersion, 7, 0)
	}
	steps[SchemaVersion+1] = sqlStep("INSERT INTO upgrade_probe VALUES(1); UPDATE user_settings SET revision=revision+1")
	if err := db.migrate(ctx, SchemaVersion+2, steps); err != nil {
		t.Fatal(err)
	}
	check(SchemaVersion+2, 9, 1)
}
