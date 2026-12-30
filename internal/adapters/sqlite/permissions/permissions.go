package permissions

import (
	"context"
	"database/sql"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const permissionPolicy = `SELECT revision,level,connectors,websites FROM permission_policy WHERE singleton`

const appPublishesPublicSearch = `EXISTS(SELECT 1 FROM json_each(pub.definition_json,'$.capabilities') c, json_each(c.value,'$.uses') u WHERE u.value IN ('search','fetch'))`

const appPermissionEntries = `SELECT p.session_id AS id,p.title,
	CASE WHEN ` + appPublishesPublicSearch + ` THEN COALESCE(rule.mode,'') ELSE '' END AS mode,
	false AS familiar,` + appPublishesPublicSearch + ` AS public_search,
	'' AS app_id
	FROM active_session_settings p JOIN active_sessions s USING(session_id)
	LEFT JOIN active_apps d ON d.app_id=p.session_id
	LEFT JOIN active_app_publications pub ON pub.app_id=d.app_id AND pub.publication_id=d.publication_id
	LEFT JOIN active_app_public_search_rules rule ON rule.app_id=d.app_id AND rule.schedule_id=''
	WHERE p.kind='app' AND s.archived_at IS NULL`

const taskPermissionEntries = `SELECT i.job_id AS id,i.title,'' AS mode,
	false AS familiar,false AS public_search,'' AS app_id
	FROM active_job_inputs i JOIN active_sessions s USING(session_id)
	WHERE i.status IN ('scheduled','paused') AND s.archived_at IS NULL
	UNION ALL
	SELECT ds.schedule_id,p.title||' · '||ds.action_name,COALESCE(rule.mode,''),false,
	(` + transaction.ScheduleUsesPublicSearch + `),ds.app_id
	FROM active_app_schedules ds
	JOIN active_apps d ON d.app_id=ds.app_id AND d.publication_id=ds.publication_id
	JOIN active_app_publications pub ON pub.app_id=ds.app_id AND pub.publication_id=ds.publication_id
	JOIN active_session_settings p ON p.session_id=ds.app_id AND p.kind='app'
	JOIN active_sessions s ON s.session_id=ds.app_id AND s.archived_at IS NULL
	LEFT JOIN active_app_public_search_rules rule ON rule.app_id=ds.app_id AND rule.schedule_id=ds.schedule_id
	WHERE ds.status IN ('active','paused')`

func readPermissionPolicy(row common.Scanner) (permissions.Snapshot, error) {
	var result permissions.Snapshot
	err := row.Scan(&result.Revision, &result.Defaults.Level, &result.Defaults.Connectors, &result.Defaults.Websites)
	return result, err
}

func (s *PermissionsStore) PermissionPolicy(ctx context.Context) (permissions.Snapshot, error) {
	return readPermissionPolicy(s.Pool.QueryRowContext(ctx, permissionPolicy))
}

func (s *PermissionsStore) PermissionSnapshot(ctx context.Context) (permissions.Snapshot, error) {
	var result permissions.Snapshot
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, common.ReadError(ctx, "permissions.begin", err)
	}
	defer tx.Rollback()
	var sites, rules, apps, appRules, tasks, taskRules int
	var editableApps, editableTasks bool
	err = tx.QueryRowContext(ctx, `WITH app_entries AS (`+appPermissionEntries+`), tasks AS (`+taskPermissionEntries+`)
		SELECT revision,level,connectors,websites,
		(SELECT count(*) FROM permission_sites),
		(SELECT count(*) FROM permission_sites WHERE mode IS NOT NULL),
		(SELECT count(*) FROM app_entries),(SELECT count(*) FROM app_entries WHERE public_search AND mode<>''),
		EXISTS(SELECT 1 FROM app_entries WHERE public_search),
		(SELECT count(*) FROM tasks),(SELECT count(*) FROM tasks WHERE public_search AND mode<>''),
		EXISTS(SELECT 1 FROM tasks WHERE public_search)
		FROM permission_policy WHERE singleton`).Scan(&result.Revision, &result.Defaults.Level, &result.Defaults.Connectors,
		&result.Defaults.Websites, &sites, &rules, &apps, &appRules, &editableApps, &tasks, &taskRules, &editableTasks)
	result.Groups = []permissions.Group{
		permissionGroup(permissions.Connectors, 0, 0, false), permissionGroup(permissions.Websites, sites, rules, true),
		permissionGroup(permissions.Apps, apps, appRules, editableApps),
		permissionGroup(permissions.Tasks, tasks, taskRules, editableTasks),
		permissionGroup(permissions.Network, 0, 0, false),
	}
	if err != nil {
		return result, common.ReadError(ctx, "permissions.counts", err)
	}
	commands, err := execInventory(ctx, tx, result.Revision)
	if err != nil {
		return result, common.ReadError(ctx, "permissions.exec", err)
	}
	result.Groups = append(result.Groups, commands.Group)
	inventory, err := s.websiteInventory(ctx, tx, result.Revision)
	if err != nil {
		return result, common.ReadError(ctx, "permissions.sites", err)
	}
	result.Groups[1] = inventory.Group
	return result, common.ReadError(ctx, "permissions.commit", tx.Commit())
}

func permissionGroup(category permissions.Category, size, rules int, editable bool) permissions.Group {
	group := permissions.Group{Category: category, ItemCount: size, PermissionCount: rules, Editable: editable}
	switch category {
	case permissions.Websites:
		group.Available = true
	case permissions.Apps, permissions.Tasks:
		group.Available = true
		if !editable {
			group.Reason = "no_independent_action_grants"
		}
	default:
		group.Reason = "no_registered_executor"
	}
	return group
}

func (s *PermissionsStore) PermissionInventory(ctx context.Context, category permissions.Category) (permissions.Inventory, error) {
	var result permissions.Inventory
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, common.ReadError(ctx, "inventory.begin", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRowContext(ctx, `SELECT revision FROM permission_policy WHERE singleton`).Scan(&result.Revision); err != nil {
		return result, common.ReadError(ctx, "inventory.revision", err)
	}
	if category == permissions.Exec {
		v, err := execInventory(ctx, tx, result.Revision)
		if err != nil {
			return v, common.ReadError(ctx, "inventory.exec", err)
		}
		return v, common.ReadError(ctx, "inventory.commit", tx.Commit())
	}
	if category == permissions.Websites {
		v, err := s.websiteInventory(ctx, tx, result.Revision)
		if err != nil {
			return v, common.ReadError(ctx, "inventory.sites", err)
		}
		return v, common.ReadError(ctx, "inventory.commit", tx.Commit())
	}
	const empty = `SELECT '','','',false,false,'' WHERE false`
	query := empty
	switch category {
	case permissions.Apps:
		query = appPermissionEntries + ` ORDER BY title,id`
	case permissions.Tasks:
		query = taskPermissionEntries + ` ORDER BY title,app_id,id`
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return result, common.ReadError(ctx, "inventory.query", err)
	}
	result.Entries, err = common.CollectRows(rows, func(row common.Scanner) (permissions.Entry, error) {
		var v permissions.Entry
		err := row.Scan(&v.ID, &v.Title, &v.Mode, &v.Familiar, &v.PublicSearch, &v.AppID)
		return v, common.ReadError(ctx, "inventory.entry", err)
	})
	if err != nil {
		return result, common.ReadError(ctx, "inventory.scan", err)
	}
	if result.Entries == nil {
		result.Entries = []permissions.Entry{}
	}
	count := 0
	editable := category == permissions.Websites
	for _, entry := range result.Entries {
		editable = editable || entry.PublicSearch
		if entry.Mode != "" && (category == permissions.Websites || entry.PublicSearch) {
			count++
		}
	}
	result.Group = permissionGroup(category, len(result.Entries), count, editable)
	return result, common.ReadError(ctx, "inventory.commit", tx.Commit())
}

func (s *PermissionsStore) SetPermissionDefaults(ctx context.Context, change permissions.DefaultsChange) error {
	if !change.Valid() {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		tag, err := tx.ExecContext(ctx, `UPDATE permission_policy SET revision=revision+1,
			connectors=COALESCE(NULLIF(?2,''),connectors),websites=COALESCE(NULLIF(?3,''),websites),level=COALESCE(NULLIF(?4,''),level)
			WHERE singleton AND revision=?1`, change.Revision, change.Connectors, change.Websites, change.Level)
		if err == nil && common.Affected(tag) == 0 {
			return recorderr.ErrConflict
		}
		if err == nil && change.Websites == permissions.AskAlways {
			policy, err := readPermissionPolicy(tx.QueryRowContext(ctx, permissionPolicy))
			if err != nil || policy.Defaults.Level.IgnoresOverrides() {
				return err
			}
			if _, err = tx.ExecContext(ctx, `DELETE FROM browser_grants`); err != nil {
				return err
			}
			return transaction.RevokeApprovals(ctx, tx, "", "")
		}
		return err
	})
}

func (s *PermissionsStore) SetWebsitePermission(ctx context.Context, id string, change permissions.RuleChange) error {
	if !change.Valid() {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.AdvancePermissionRevision(ctx, tx, change.Revision); err != nil {
			return err
		}
		var origin string
		var level permissions.Level
		if err := tx.QueryRowContext(ctx, `SELECT origin,level FROM permission_sites CROSS JOIN permission_policy WHERE site_id=?1 AND singleton`, id).Scan(&origin, &level); err != nil {
			return transaction.Missing(err)
		}
		if change.DefaultEnabled != nil {
			var ruleID string
			if err := tx.QueryRowContext(ctx, `SELECT rule_id FROM permission_website_defaults WHERE origin=?1`, origin).Scan(&ruleID); err != nil {
				return transaction.Missing(err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO permission_website_overrides(rule_id,is_disabled) VALUES(?1,?2) ON CONFLICT(rule_id) DO UPDATE SET is_disabled=excluded.is_disabled`, ruleID, !*change.DefaultEnabled); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `UPDATE permission_sites SET mode=NULLIF(?2,'default'),updated_at=utc_now() WHERE site_id=?1`, id, change.Mode); err != nil {
			return err
		}
		// An inactive restriction must not cancel a pending card or revoke
		// a task/window grant. Unattended work checks the saved rule on every use.
		if level.IgnoresOverrides() && (change.Mode == permissions.Ask || change.Mode == permissions.Deny) {
			return nil
		}
		if change.Mode != permissions.Allow {
			return s.revokeWebsiteScope(ctx, tx, origin, change.DefaultEnabled == nil)
		}
		return nil
	})
}

func (s *PermissionsStore) SetDynamicPublicSearchPermission(ctx context.Context, appID, scheduleID string, change permissions.RuleChange) error {
	if !change.ValidPublicSearch() || appID == "" || (scheduleID != "" && !dynamicdata.ValidScheduleID(scheduleID)) {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		query := `SELECT 1 FROM (` + appPermissionEntries + `) entries WHERE id=?1 AND public_search`
		args := []any{appID}
		if scheduleID != "" {
			query = `SELECT 1 FROM (` + taskPermissionEntries + `) entries WHERE app_id=?1 AND id=?2 AND public_search`
			args = append(args, scheduleID)
		}
		var present int
		if err := tx.QueryRowContext(ctx, query, args...).Scan(&present); err != nil {
			return transaction.Missing(err)
		}
		if err := transaction.AdvancePermissionRevision(ctx, tx, change.Revision); err != nil {
			return err
		}
		if change.Mode == permissions.Default {
			_, err := tx.ExecContext(ctx, `DELETE FROM app_public_search_rules WHERE app_id=?1 AND schedule_id=?2`, appID, scheduleID)
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO app_public_search_rules(app_id,schedule_id,mode)
			VALUES(?1,?2,?3) ON CONFLICT (app_id,schedule_id) DO UPDATE SET mode=EXCLUDED.mode`, appID, scheduleID, change.Mode); err != nil {
			return err
		}
		if change.Mode != permissions.Deny {
			return nil
		}
		// An upstream request can already be in flight. Invalidate its run even if
		// the user later resumes access. Preserve any action already committed.
		_, err := tx.ExecContext(ctx, `UPDATE app_schedule_runs AS r SET is_public_search_revoked=true
			FROM active_app_schedules ds
			JOIN active_app_publications pub ON pub.app_id=ds.app_id AND pub.publication_id=ds.publication_id
			WHERE r.app_id=ds.app_id AND r.schedule_id=ds.schedule_id AND r.app_id=?1
			AND (?2='' OR ds.schedule_id=?2) AND r.status='running' AND `+transaction.ScheduleUsesPublicSearch+`
			AND NOT EXISTS (SELECT 1 FROM active_app_receipts a WHERE a.app_id=r.app_id AND a.action_id=r.action_id)`,
			appID, scheduleID)
		return err
	})
}

func (s *PermissionsStore) ResetPermissionPolicy(ctx context.Context, revision int64) error {
	if revision < 1 {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.AdvancePermissionRevision(ctx, tx, revision); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE permission_policy SET connectors=?1,websites=?2,exec_mode='ask',level='auto' WHERE singleton`,
			permissions.AskSensitive, permissions.AskNewSites); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE permission_sites SET mode=NULL,updated_at=utc_now()
			WHERE mode IS NOT NULL`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM browser_task_grants; DELETE FROM browser_grants; DELETE FROM permission_website_overrides`); err != nil {
			return err
		}
		if err := revokeExec(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM app_public_search_rules`); err != nil {
			return err
		}
		return transaction.RevokeApprovals(ctx, tx, "", "")
	})
}
