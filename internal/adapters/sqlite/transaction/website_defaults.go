package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

type defaultRecord struct {
	permissions.WebsiteRule
	Version  string
	Disabled bool
	Active   bool
	UserMode string
}

func WebsiteDefaultRecords(ctx context.Context, tx *common.Tx) ([]defaultRecord, error) {
	rows, err := tx.QueryContext(ctx, `SELECT d.rule_id,d.origin,d.is_subdomain_included,d.version,COALESCE(o.is_disabled,false),COALESCE(s.mode,''),c.is_enabled
 FROM permission_website_defaults d
 JOIN permission_website_catalog c ON c.singleton=1
 LEFT JOIN permission_website_overrides o ON o.rule_id=d.rule_id
 LEFT JOIN permission_sites s ON s.origin=d.origin ORDER BY d.rule_id`)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (defaultRecord, error) {
		var r defaultRecord
		err := row.Scan(&r.ID, &r.Origin, &r.IncludeSubdomains, &r.Version, &r.Disabled, &r.UserMode, &r.Active)
		return r, err
	})
}

func ReadWebsiteFacts(ctx context.Context, tx *common.Tx, session, work, origin, window string, unattended bool, f *permissions.Facts, matcher permissions.WebsiteMatcher) error {
	err := tx.QueryRowContext(ctx, `SELECT
			COALESCE((SELECT mode FROM permission_sites WHERE origin=?3),''),
			EXISTS(SELECT 1 FROM active_browser_grants WHERE session_id=?1 AND browser_run_id=?4 AND origin=?3 AND expires_at>utc_now()),
			EXISTS(SELECT 1 FROM active_browser_task_grants g JOIN active_work_items w ON w.work_id=g.work_id
				WHERE g.session_id=?1 AND g.work_id=?2 AND (g.origin=?3 OR g.origin='*') AND w.session_id=g.session_id AND w.status IN ('queued','running'))`,
		session, work, origin, window).Scan(&f.SiteRule, &f.WindowGrant, &f.TaskGrant)
	if err != nil {
		return err
	}
	// Apply the task's level before a parent domain can mask a site allow.
	*f = f.ForTask(unattended)
	if matcher == nil {
		return nil
	}
	records, err := WebsiteDefaultRecords(ctx, tx)
	if err != nil {
		return err
	}
	ApplyWebsiteDefaultFacts(origin, f, matcher, records)
	return nil
}

func ApplyWebsiteDefaultFacts(origin string, f *permissions.Facts, matcher permissions.WebsiteMatcher, records []defaultRecord) {
	if matcher == nil {
		return
	}
	rules := make([]permissions.WebsiteRule, 0, len(records))
	for _, r := range records {
		rules = append(rules, r.WebsiteRule)
		if !f.Defaults.Level.IgnoresOverrides() && matcher(origin, []permissions.WebsiteRule{r.WebsiteRule}) != "" {
			// Restrictions on a domain-wide preset also restrict its descendants.
			if r.UserMode == permissions.Deny {
				f.SiteRule = permissions.Deny
			} else if r.UserMode == permissions.Ask && f.SiteRule != permissions.Deny {
				f.SiteRule = permissions.Ask
			}
		}
	}
	id := matcher(origin, rules)
	for _, r := range records {
		if r.ID == id && r.Active && !r.Disabled {
			f.DefaultRuleID = id
			break
		}
	}
}
