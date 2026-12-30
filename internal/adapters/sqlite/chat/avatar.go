package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const avatarColumns = `a.active_asset_stem, a.image_path, a.dark_image_path, a.chat_theme_color,
	a.chat_theme_color_override, a.revision, unixepoch(substr(a.updated_at,1,19))*1000+CAST(substr(a.updated_at,21,3) AS INTEGER)`

const avatarSelect = `SELECT ` + avatarColumns + `, w.image_path, w.dark_image_path,
	COALESCE(j.avatar_job_id,''),COALESCE(j.candidate_id,''),COALESCE(j.status,''),COALESCE(unixepoch(substr(j.next_attempt_at,1,19)),0),j.slots_json,
	COALESCE(c.species,''),COALESCE(c.has_limbs,0),m.assets_json,CASE WHEN m.avatar_job_id=j.avatar_job_id THEN m.plan_json END
	FROM avatar_state a LEFT JOIN avatar_working_state w USING(singleton)
	LEFT JOIN avatar_job j USING(singleton)
	LEFT JOIN active_avatar_candidates c ON c.candidate_id=j.candidate_id
	LEFT JOIN avatar_motion_plans m ON m.candidate_id=j.candidate_id
 WHERE a.singleton`

func scanAvatar(row common.Scanner) (identitydata.AvatarState, error) {
	var avatar identitydata.AvatarState
	var job identitydata.AvatarJob
	err := row.Scan(&avatar.ActiveStem, &avatar.ImagePath, &avatar.DarkmodeImagePath,
		&avatar.ChatThemeColor, &avatar.ChatThemeColorOverride, &avatar.Revision, &avatar.UpdatedAtMS,
		&avatar.WorkingImagePath, &avatar.WorkingDarkmodeImagePath,
		&job.ID, &job.CandidateID, &job.Status, &job.RetryAt, common.JsonInto(&job.Slots), &job.Species, &job.HasLimbs, common.JsonInto(&job.Assets), common.JsonInto(&job.Motion))
	if job.ID != "" {
		avatar.Job = &job
	}
	return avatar, err
}

// Avatar returns the default zero-value state until an appearance is stored.
func (s *ChatStore) Avatar(ctx context.Context) (identitydata.AvatarState, error) {
	avatar, err := scanAvatar(s.Pool.QueryRowContext(ctx, avatarSelect))
	if errors.Is(err, sql.ErrNoRows) {
		return identitydata.AvatarState{}, nil
	}
	if err != nil {
		return identitydata.AvatarState{}, fmt.Errorf("read avatar: %w", err)
	}
	return avatar, nil
}

func (s *ChatStore) UpdateAvatar(ctx context.Context, update identitydata.AvatarUpdate) (identitydata.AvatarState, error) {
	return s.changeAvatar(ctx, update, nil)
}

type avatarMutation func(*common.Tx, identitydata.AvatarState) error

func (s *ChatStore) changeAvatar(ctx context.Context, update identitydata.AvatarUpdate, mutate avatarMutation) (identitydata.AvatarState, error) {
	if mutate == nil && update == (identitydata.AvatarUpdate{}) {
		return s.Avatar(ctx)
	}
	var avatar identitydata.AvatarState
	err := s.Write(ctx, func(tx *common.Tx) error {
		if mutate == nil && update.ChatThemeColorOverride != nil {
			if err := applySkinOverride(ctx, tx, *update.ChatThemeColorOverride); err != nil {
				return err
			}
		}
		const selectForUpdate = avatarSelect + " "
		current, err := scanAvatar(tx.QueryRowContext(ctx, selectForUpdate))
		if errors.Is(err, sql.ErrNoRows) {
			if !hasText(update.ActiveStem) && !hasText(update.ImagePath) &&
				!hasText(update.DarkmodeImagePath) && !hasText(update.ChatThemeColorOverride) &&
				!hasText(update.WorkingImagePath) && !hasText(update.WorkingDarkmodeImagePath) {
				return nil
			}
			// Another writer may have initialized the singleton while we were reading.
			if _, err := tx.ExecContext(ctx, "INSERT INTO avatar_state (singleton) VALUES (true) ON CONFLICT DO NOTHING"); err != nil {
				return err
			}
			current, err = scanAvatar(tx.QueryRowContext(ctx, selectForUpdate))
		}
		if err != nil {
			return err
		}

		if update.ExpectedRevision != nil && *update.ExpectedRevision != current.Revision {
			return recorderr.ErrConflict
		}
		if mutate != nil {
			if err := mutate(tx, current); err != nil {
				return err
			}
		} else if update.ImagePath != nil {
			if _, err := tx.ExecContext(ctx, "DELETE FROM avatar_job"); err != nil {
				return err
			}
		} else if current.Job != nil && (update.DarkmodeImagePath != nil || update.WorkingImagePath != nil || update.WorkingDarkmodeImagePath != nil) {
			// A manually supplied variant stops automated repairs without
			// changing which main portrait is selected.
			if _, err := tx.ExecContext(ctx, `UPDATE avatar_job SET avatar_job_id=?,status='partial',next_attempt_at=NULL,slots_json='[]' WHERE singleton`, recorderr.NewID()); err != nil {
				return err
			}
		}
		next := current
		if update.ActiveStem != nil {
			next.ActiveStem = *update.ActiveStem
		}
		if update.ImagePath != nil {
			next.ImagePath = *update.ImagePath
			if next.ImagePath == "" || next.ImagePath != current.ImagePath {
				next.ChatThemeColor = nil
			}
			if next.ImagePath != "" && update.ChatThemeColor != nil {
				next.ChatThemeColor = update.ChatThemeColor
			}
		}
		imageChanged := next.ImagePath != current.ImagePath
		if imageChanged {
			next.DarkmodeImagePath = nil
		}
		if update.DarkmodeImagePath != nil {
			next.DarkmodeImagePath = nullableString(update.DarkmodeImagePath)
		}
		if update.ChatThemeColorOverride != nil {
			next.ChatThemeColorOverride = nullableString(update.ChatThemeColorOverride)
		}
		if update.WorkingImagePath != nil {
			next.WorkingImagePath = nullableString(update.WorkingImagePath)
		}
		if update.WorkingDarkmodeImagePath != nil {
			next.WorkingDarkmodeImagePath = nullableString(update.WorkingDarkmodeImagePath)
		}
		darkChanged := !SameString(next.DarkmodeImagePath, current.DarkmodeImagePath)
		workingChanged := !SameString(next.WorkingImagePath, current.WorkingImagePath) ||
			!SameString(next.WorkingDarkmodeImagePath, current.WorkingDarkmodeImagePath)
		// Different candidates may have identical pixels. Notify clients even
		// then, but never bump the revision for worker progress alone.
		selected := mutate != nil && hasText(update.ImagePath)
		if !selected && !update.MediaChanged && !(mutate == nil && update.ImagePath != nil && current.Job != nil) && next.ActiveStem == current.ActiveStem && !imageChanged && !darkChanged &&
			!workingChanged && SameString(next.ChatThemeColor, current.ChatThemeColor) && SameString(next.ChatThemeColorOverride, current.ChatThemeColorOverride) {
			avatar, err = scanAvatar(tx.QueryRowContext(ctx, avatarSelect))
			return err
		}
		if workingChanged {
			if err := saveWorkingAvatar(ctx, tx, next); err != nil {
				return err
			}
		}

		result, err := tx.ExecContext(ctx, `
			UPDATE avatar_state AS a SET
				active_asset_stem=?1,
				image_path=?2,
				dark_image_path=?3,
				chat_theme_color_override=?4,
				chat_theme_color=?5,
				revision=revision+1,
				updated_at=utc_now()
			WHERE singleton AND revision=?6`,
			next.ActiveStem, next.ImagePath, next.DarkmodeImagePath, next.ChatThemeColorOverride,
			next.ChatThemeColor, current.Revision)
		if err != nil {
			return err
		}
		if common.Affected(result) != 1 {
			return recorderr.ErrConflict
		}
		avatar, err = scanAvatar(tx.QueryRowContext(ctx, avatarSelect))
		return err
	})
	if err != nil {
		return identitydata.AvatarState{}, fmt.Errorf("update avatar: %w", err)
	}
	return avatar, nil
}

func saveWorkingAvatar(ctx context.Context, tx *common.Tx, avatar identitydata.AvatarState) error {
	if avatar.WorkingImagePath == nil && avatar.WorkingDarkmodeImagePath == nil {
		_, err := tx.ExecContext(ctx, "DELETE FROM avatar_working_state WHERE singleton")
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO avatar_working_state (singleton, image_path, dark_image_path)
		VALUES (true, ?1, ?2) ON CONFLICT (singleton) DO UPDATE SET
		image_path=EXCLUDED.image_path, dark_image_path=EXCLUDED.dark_image_path`,
		avatar.WorkingImagePath, avatar.WorkingDarkmodeImagePath)
	return err
}

func nullableString(value *string) *string {
	if *value == "" {
		return nil
	}
	return value
}

func SameString(a, b *string) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func hasText(value *string) bool {
	return value != nil && *value != ""
}
