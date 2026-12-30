package chat

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	skindata "github.com/dearsprout/sprout/internal/features/skins/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// The skin is shared by all sessions. Avatar colour changes update its
// bubble source in the same transaction as the avatar.
const skinQuery = `SELECT (SELECT settings_json FROM assistant_settings WHERE setting_id='assistant.skin')`

func readSkin(row common.Scanner) (skindata.State, error) {
	var state skindata.State
	err := row.Scan(common.JsonInto(&state))
	state.Defaults()
	return state, err
}

func (s *ChatStore) SkinState(ctx context.Context) (skindata.State, error) {
	return readSkin(s.Pool.QueryRowContext(ctx, skinQuery))
}

func writeSkin(ctx context.Context, tx *common.Tx, state skindata.State) error {
	state.Revision++
	_, err := tx.ExecContext(ctx, `INSERT INTO assistant_settings(setting_id,settings_json) VALUES('assistant.skin',?)
        ON CONFLICT(setting_id) DO UPDATE SET settings_json=excluded.settings_json,updated_at=utc_now()`, common.JsonBind(state))
	return err
}

// Runs even when reapplying the same avatar colour after choosing a skin.
func applySkinOverride(ctx context.Context, tx *common.Tx, color string) error {
	current, err := readSkin(tx.QueryRowContext(ctx, skinQuery))
	if err != nil {
		return err
	}
	next := current
	next.Override(color)
	if current == next {
		return nil
	}
	return writeSkin(ctx, tx, next)
}

func (s *ChatStore) CommitSkin(ctx context.Context, state skindata.State, color string, work *workdata.Work, card *skindata.Card) error {
	save := func(tx *common.Tx) error {
		if work != nil {
			if _, err := transaction.AssertLease(ctx, tx, *work); err != nil {
				return err
			}
			if card != nil {
				if err := transaction.StoreDomain(ctx, tx, work.ID, "skin", card); err != nil {
					return err
				}
			}
		}
		current, err := readSkin(tx.QueryRowContext(ctx, skinQuery))
		if err != nil {
			return err
		}
		if current.Revision != state.Revision {
			return record.ErrConflict
		}
		return writeSkin(ctx, tx, state)
	}
	if color == "" {
		return s.Write(ctx, save)
	}
	_, err := s.changeAvatar(ctx, identitydata.AvatarUpdate{ChatThemeColorOverride: &color}, func(tx *common.Tx, _ identitydata.AvatarState) error { return save(tx) })
	return err
}
