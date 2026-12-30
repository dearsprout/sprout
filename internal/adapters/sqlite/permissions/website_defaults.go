package permissions

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

// ConfigureWebsiteDefaults runs at bootstrap before workers. Catalog replacement
// never changes user modes or disabled-rule tombstones.
func (s *PermissionsStore) ConfigureWebsiteDefaults(ctx context.Context, catalog permissions.WebsiteCatalog, enabled bool, matcher permissions.WebsiteMatcher) error {
	if matcher == nil {
		return fmt.Errorf("website default matcher required")
	}
	payload, err := json.Marshal(catalog)
	if err != nil {
		return err
	}
	err = s.Write(ctx, func(tx *common.Tx) error {
		var prior string
		var active bool
		err := tx.QueryRowContext(ctx, `SELECT catalog_json,is_enabled FROM permission_website_catalog WHERE singleton=1`).Scan(&prior, &active)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if prior == string(payload) && active == enabled {
			return nil
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM permission_website_defaults`); err != nil {
			return err
		}
		for _, r := range catalog.Rules {
			if _, err = tx.ExecContext(ctx, `INSERT INTO permission_website_defaults(rule_id,origin,is_subdomain_included,version) VALUES(?1,?2,?3,?4)`, r.ID, r.Origin, r.IncludeSubdomains, catalog.Version); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id) VALUES(?1,?2) ON CONFLICT DO NOTHING`, r.Origin, permissions.SiteID(r.Origin)); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO permission_website_catalog(singleton,is_enabled,catalog_json) VALUES(1,?1,?2) ON CONFLICT(singleton) DO UPDATE SET is_enabled=excluded.is_enabled,catalog_json=excluded.catalog_json`, enabled, string(payload)); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE permission_policy SET revision=revision+1 WHERE singleton; DELETE FROM browser_grants`); err != nil {
			return err
		}
		return transaction.RevokeApprovals(ctx, tx, "", "")
	})
	if err == nil {
		s.WebsiteMatcher = matcher
	}
	return err
}

func (s *PermissionsStore) websiteInventory(ctx context.Context, tx *common.Tx, revision int64) (permissions.Inventory, error) {
	out := permissions.Inventory{Revision: revision, Entries: []permissions.Entry{}}
	records, err := transaction.WebsiteDefaultRecords(ctx, tx)
	if err != nil {
		return out, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT site_id,origin,COALESCE(mode,'') FROM permission_sites ORDER BY origin`)
	if err != nil {
		return out, err
	}
	entries, err := common.CollectRows(rows, func(row common.Scanner) (permissions.Entry, error) {
		var e permissions.Entry
		err := row.Scan(&e.ID, &e.Title, &e.UserMode)
		return e, err
	})
	if err != nil {
		return out, err
	}
	var mode string
	if err := tx.QueryRowContext(ctx, `SELECT websites FROM permission_policy WHERE singleton`).Scan(&mode); err != nil {
		return out, err
	}
	rules := make([]permissions.WebsiteRule, 0, len(records))
	for _, r := range records {
		rules = append(rules, r.WebsiteRule)
	}
	count := 0
	for _, e := range entries {
		e.Mode = e.UserMode
		if e.UserMode != "" {
			e.Source = "user"
		}
		id := ""
		if s.WebsiteMatcher != nil {
			id = s.WebsiteMatcher(e.Title, rules)
		}
		for _, r := range records {
			if r.ID == id {
				e.DefaultRuleID = r.ID
				e.DefaultVersion = r.Version
				e.IncludeSubdomains = r.IncludeSubdomains
				e.DefaultEnabled = r.Active && !r.Disabled
				if e.Source == "" {
					e.Source = "system_default"
				}
				if e.Mode == "" && e.DefaultEnabled {
					e.Mode = permissions.Allow
				}
			}
		}
		f := permissions.Facts{Defaults: permissions.Defaults{Websites: mode}, SiteRule: e.UserMode}
		transaction.ApplyWebsiteDefaultFacts(e.Title, &f, s.WebsiteMatcher, records)
		if f.SiteRule != "" {
			e.Mode = f.SiteRule
			e.Source = "user"
		} else if e.Mode == permissions.Allow && mode == permissions.AskAlways {
			e.Mode = permissions.Ask
		}
		if e.Source == "" {
			e.Source = "observed"
		}
		e.Familiar = e.Mode == permissions.Allow
		if e.Mode != "" {
			count++
		}
		out.Entries = append(out.Entries, e)
	}
	out.Group = permissionGroup(permissions.Websites, len(out.Entries), count, true)
	return out, nil
}

func (s *PermissionsStore) revokeWebsiteScope(ctx context.Context, tx *common.Tx, origin string, taskGrants bool) error {
	var rule permissions.WebsiteRule
	err := tx.QueryRowContext(ctx, `SELECT rule_id,origin,is_subdomain_included FROM permission_website_defaults WHERE origin=?1`, origin).Scan(&rule.ID, &rule.Origin, &rule.IncludeSubdomains)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT origin FROM permission_sites`)
	if err != nil {
		return err
	}
	origins, err := common.CollectRows(rows, func(row common.Scanner) (string, error) { var o string; err := row.Scan(&o); return o, err })
	if err != nil {
		return err
	}
	for _, o := range origins {
		matches := o == origin || rule.ID != "" && s.WebsiteMatcher != nil && s.WebsiteMatcher(o, []permissions.WebsiteRule{rule}) != ""
		if !matches {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM browser_grants WHERE origin=?1`, o); err != nil {
			return err
		}
		if taskGrants {
			if _, err := tx.ExecContext(ctx, `DELETE FROM browser_task_grants WHERE origin=?1`, o); err != nil {
				return err
			}
		}
		if err := transaction.RevokeApprovals(ctx, tx, "", o); err != nil {
			return err
		}
	}
	return nil
}
