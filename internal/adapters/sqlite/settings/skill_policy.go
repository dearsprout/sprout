package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func scanSkillPolicy(row common.Scanner) (skills.Policy, error) {
	var policy skills.Policy
	err := row.Scan(&policy.Enabled, &policy.GrantVersion, common.JsonInto(&policy.Grants), &policy.Revision)
	return policy, err
}

func (s *SettingsStore) SkillPolicies(ctx context.Context) (map[string]skills.Policy, error) {
	rows, err := s.Pool.QueryContext(ctx, "SELECT skill_id, "+transaction.SkillPolicyColumns+" FROM skill_policies")
	if err != nil {
		return nil, fmt.Errorf("list skill policies: %w", err)
	}
	defer rows.Close()

	policies := make(map[string]skills.Policy)
	for rows.Next() {
		var id string
		var policy skills.Policy
		if err := rows.Scan(&id, &policy.Enabled, &policy.GrantVersion, common.JsonInto(&policy.Grants), &policy.Revision); err != nil {
			return nil, fmt.Errorf("scan skill policy: %w", err)
		}
		policies[id] = policy
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list skill policies: %w", err)
	}
	return policies, nil
}

func (s *SettingsStore) SkillPolicy(ctx context.Context, id string) (skills.Policy, error) {
	policy, err := scanSkillPolicy(s.Pool.QueryRowContext(ctx,
		"SELECT "+transaction.SkillPolicyColumns+" FROM skill_policies WHERE skill_id=?1", id))
	if errors.Is(err, sql.ErrNoRows) {
		return skills.Policy{Enabled: true}, nil
	}
	if err != nil {
		return skills.Policy{}, fmt.Errorf("read skill policy: %w", err)
	}
	return policy, nil
}

func (s *SettingsStore) SaveSkillPolicy(ctx context.Context, id string, policy skills.Policy, expectedRevision int64) (skills.Policy, error) {
	var saved skills.Policy
	err := s.Write(ctx, func(tx *common.Tx) error {
		var row common.Scanner
		if expectedRevision == 0 {
			row = tx.QueryRowContext(ctx, `INSERT INTO skill_policies (skill_id,is_enabled,grant_version,grants_json,revision)
			VALUES (?1,?2,?3,COALESCE(?4,'[]'),1)
			ON CONFLICT (skill_id) DO NOTHING RETURNING `+transaction.SkillPolicyColumns,
				id, policy.Enabled, policy.GrantVersion, common.JsonArray(policy.Grants))
		} else {
			row = tx.QueryRowContext(ctx, `UPDATE skill_policies
			SET is_enabled=?2, grant_version=?3, grants_json=COALESCE(?4,'[]'), revision=revision+1
			WHERE skill_id=?1 AND revision=?5 RETURNING `+transaction.SkillPolicyColumns,
				id, policy.Enabled, policy.GrantVersion, common.JsonArray(policy.Grants), expectedRevision)
		}

		var err error
		saved, err = scanSkillPolicy(row)
		if errors.Is(err, sql.ErrNoRows) {
			return recorderr.ErrConflict
		}
		if err != nil {
			return fmt.Errorf("save skill policy: %w", err)
		}
		return nil
	})
	return saved, err
}
