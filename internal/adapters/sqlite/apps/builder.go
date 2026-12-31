package apps

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const builderRole = workdata.DelegationAppBuilder

type prepareBuild = func(workdata.Work, workdata.Submission, *workdata.Work) (workdata.Submission, error)

// Serialize fresh admissions with send, cancellation and publication.
func (s *AppsStore) SubmitAppBuild(ctx context.Context, w workdata.Work, id string, brief appsdata.Brief, prepare prepareBuild) (appsdata.BuildReceipt, error) {
	var receipt appsdata.BuildReceipt
	err := s.Write(ctx, func(tx *common.Tx) error {
		parent, agent, err := transaction.LeasedDelegationWork(ctx, tx, w)
		if err != nil {
			return err
		}
		if !parent.InteractiveChat() || agent != "root:"+w.SessionID || prepare == nil || id == "" {
			return recorderr.ErrInvalid
		}
		if brief.UpgradeToDynamic && (brief.AppID == "" || brief.Kind == "static" || brief.ForceNew) {
			return recorderr.ErrInvalid
		}
		if brief.AppID != "" {
			if err := requireDynamicEditWork(ctx, tx, w); err != nil {
				return err
			}
		}
		var found bool
		if receipt, found, err = buildReceipt(ctx, tx, w, id); err != nil || found {
			return err
		}
		if brief.AppID != "" {
			brief.Kind, _, err = transaction.AppHead(ctx, tx, brief.AppID)
			if err != nil {
				return err
			}
			if brief.UpgradeToDynamic {
				if brief.Kind != "static" {
					return dynamicdata.ErrPublicationChanged
				}
				page, err := transaction.LoadStaticPage(ctx, tx, brief.AppID, "")
				if err != nil {
					return err
				}
				brief.Title = page.SessionTitle
				brief.Kind = "dynamic"
			}
		}
		if receipt, found, err = existingBuild(ctx, tx, w, brief); err != nil || found {
			return err
		}
		brief.ForceNew = false
		b := appsdata.Build{ID: id, Brief: brief}
		in := workdata.Submission{ID: id, SessionID: w.SessionID, Kind: workdata.KindSubagent, ParentID: w.ID, Text: brief.Request, DelegationTitle: brief.Title, DelegationRole: builderRole}
		if brief.AppID == "" {
			active, err := activeAppTitles(ctx, tx)
			if err != nil {
				return err
			}
			if err := appsdata.CheckNewTitle(brief.Title, active); err != nil {
				return err
			}
		}
		in, err = prepare(parent, in, nil)
		if err != nil {
			return err
		}
		receipt = appsdata.BuildReceipt{ID: b.ID, Accepted: true}
		return transaction.AdmitAppBuilder(ctx, tx, in, b)
	})
	return receipt, err
}

func (s *AppsStore) ActiveAppTitles(ctx context.Context) ([]appsdata.AppTitle, error) {
	return activeAppTitles(ctx, s.Pool)
}

func activeAppTitles(ctx context.Context, db common.Queryer) ([]appsdata.AppTitle, error) {
	rows, err := db.QueryContext(ctx, `SELECT p.session_id,p.title FROM active_session_settings p
 JOIN active_sessions a USING(session_id) WHERE p.kind='app' AND a.archived_at IS NULL
 ORDER BY a.updated_at DESC,p.session_id`)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (appsdata.AppTitle, error) {
		var app appsdata.AppTitle
		err := row.Scan(&app.ID, &app.Title)
		return app, err
	})
}

func (s *AppsStore) LoadAppBuild(ctx context.Context, w workdata.Work) (appsdata.Build, error) {
	var b appsdata.Build
	err := s.Pool.QueryRowContext(ctx, `SELECT b.payload_json FROM work_records b JOIN active_work_items w USING(work_id) WHERE w.work_id=?1 AND w.session_id=?2 AND b.domain=?3 AND w.metadata_json->>'delegationRole'=?3`, w.ID, w.SessionID, builderRole).Scan(common.JsonInto(&b))
	if err == nil {
		err = resolveEditKind(ctx, s.Pool, &b)
	}
	return b, transaction.Missing(err)
}

func (s *AppsStore) AppHead(ctx context.Context, id string) (string, string, error) {
	return transaction.AppHead(ctx, s.Pool, id)
}

// Legacy retries can carry a guessed kind. Normalize both sides of the
// lease check only before seeding. Never reinterpret an existing draft.
func resolveEditKind(ctx context.Context, db transaction.RowQueryer, b *appsdata.Build) error {
	if b.Brief.UpgradeToDynamic || b.Ready || b.Brief.AppID == "" || b.Published != "" {
		return nil
	}
	kind, _, err := transaction.AppHead(ctx, db, b.Brief.AppID)
	if err == nil {
		b.Brief.Kind = kind
	}
	return err
}

func checkBuild(ctx context.Context, tx *common.Tx, w workdata.Work, b appsdata.Build, publishing bool) error {
	if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
		return err
	}
	var stored appsdata.Build
	if err := tx.QueryRowContext(ctx, `SELECT b.payload_json FROM active_work_items w JOIN work_records b USING(work_id)
 JOIN active_sessions a USING(session_id) WHERE w.work_id=?1 AND w.session_id=?2 AND w.kind='subagent' AND a.archived_at IS NULL
 AND w.metadata_json->>'delegationRole'=?3 AND b.domain=?3 AND b.payload_json->>'published' IS NULL`, w.ID, w.SessionID, builderRole).Scan(common.JsonInto(&stored)); err != nil {
		return transaction.Missing(err)
	}
	if err := resolveEditKind(ctx, tx, &stored); err != nil {
		return err
	}
	if stored.FromIdea != b.FromIdea || stored.IdeaIcon != b.IdeaIcon || stored.ID != b.ID || stored.Brief != b.Brief || stored.Answer != b.Answer || !slices.Equal(stored.ResumeMessages, b.ResumeMessages) || stored.InputSeq != b.InputSeq || b.Published != "" || (stored.Ready && stored.Base != b.Base) {
		return recorderr.ErrConflict
	}
	if publishing {
		if err := transaction.CheckWorkInputSequence(ctx, tx, w, b.InputSeq); err != nil {
			return err
		}
		if !stored.Ready || !stored.Reviewed() || !b.Reviewed() ||
			stored.AuditDigest != b.AuditDigest || stored.ContentReview.SourceDigest != b.ContentReview.SourceDigest ||
			stored.ContentReview.InputDigest != b.ContentReview.InputDigest || stored.SecurityReview.InputDigest != b.SecurityReview.InputDigest ||
			stored.Plan == nil || b.Plan == nil || stored.Plan.Icon != b.Plan.Icon {
			return recorderr.ErrConflict
		}
	}
	return nil
}

func (s *AppsStore) SaveAppBuild(ctx context.Context, w workdata.Work, b appsdata.Build) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := checkBuild(ctx, tx, w, b, false); err != nil {
			return err
		}
		return transaction.StoreDomain(ctx, tx, w.ID, builderRole, b)
	})
}

func (s *AppsStore) RecentAppPages(ctx context.Context, limit int) ([]appsdata.PublishedPage, error) {
	return transaction.RecentAppPages(ctx, s.Pool, limit)
}

func (s *AppsStore) AppBuildSource(ctx context.Context, b appsdata.Brief) (dynamicdata.Source, string, dynamicdata.Definition, error) {
	var source dynamicdata.Source
	var version string
	var def dynamicdata.Definition
	if b.Kind == "static" || b.UpgradeToDynamic {
		p, err := s.StaticPage(ctx, b.AppID, "")
		return dynamicdata.Source{Title: p.SessionTitle, HTML: string(p.Files[p.Publication.Entry])}, p.Publication.Version, def, err
	}
	err := s.Pool.QueryRowContext(ctx, `SELECT pub.publication_id,pub.title,pub.html,pub.program,d.state_json,pub.definition_json`+dynamicPublications, b.AppID, "").Scan(&version, &source.Title, &source.HTML, &source.Program, common.JsonInto(&source.InitialState), common.JsonInto(&def))
	return source, version, def, transaction.Missing(err)
}

// One commit advances the publication and records its receipt. A restarted
// worker can then finish without publishing twice. Preview work follows commit.
func (s *AppsStore) PublishAppBuild(ctx context.Context, w workdata.Work, b appsdata.Build, source dynamicdata.Source, page appsdata.StaticPage) (appsdata.Build, error) {
	var def dynamicdata.Definition
	var err error
	id := b.Brief.AppID
	if id == "" {
		id = b.ID
	}
	if !b.Reviewed() || b.Plan == nil || source.Title != b.Brief.Title || (b.FromIdea && (len(source.Capabilities) > 0 || b.Brief.AppID != "")) {
		return b, recorderr.ErrInvalid
	}
	sourceDigest := appsdata.ReviewSourceDigest(source)
	if b.Brief.Kind == "dynamic" {
		source, def, err = s.Rules.Programs.InspectSource(ctx, source)
		if err != nil {
			return b, err
		}
	} else if !page.Verify(id, page.Publication.Version) || string(page.Files[page.Publication.Entry]) != source.HTML {
		return b, recorderr.ErrInvalid
	}
	if sourceDigest != b.ContentReview.SourceDigest {
		return b, recorderr.ErrInvalid
	}
	err = s.Write(ctx, func(tx *common.Tx) error {
		if err := checkBuild(ctx, tx, w, b, true); err != nil {
			return err
		}
		if b.Brief.AppID == "" {
			session, created, err := transaction.CreateSession(ctx, tx, chatdata.SessionInput{ID: id, Title: source.Title, Kind: chatdata.SessionApp})
			if err != nil {
				return err
			}
			if !created {
				return recorderr.ErrConflict
			}
			if err := transaction.AppendSessionEvent(ctx, tx, session, "created"); err != nil {
				return err
			}
		} else {
			if b.Brief.HasLiveState() {
				if err := requireDynamicEditVersion(ctx, tx, id, b.Base); err != nil {
					return err
				}
			} else {
				kind, version, err := transaction.AppHead(ctx, tx, id)
				if err != nil {
					return err
				}
				if kind != "static" || version != b.Base {
					return dynamicdata.ErrPublicationChanged
				}
				if _, err := transaction.LoadStaticPage(ctx, tx, id, ""); err != nil {
					return err
				}
			}
		}
		if !b.Brief.UpgradeToDynamic {
			if err := transaction.PublishAppIcon(ctx, tx, id, b.Plan.Icon, b.Brief.AppID != ""); err != nil {
				return err
			}
			if b.Brief.AppID != "" {
				if err := syncDynamicEditTitle(ctx, tx, id, source.Title); err != nil {
					return err
				}
			}
		}
		if b.Brief.Kind == "dynamic" {
			pub, err := PublishDynamic(ctx, tx, id, source, def, sql.NullString{}, sql.NullString{}, nil)
			if err != nil {
				return err
			}
			if b.Brief.UpgradeToDynamic {
				// PublishDynamic needs to see the previous page for its page_changed event.
				// Retain immutable static versions for historical links.
				if _, err := tx.ExecContext(ctx, `DELETE FROM session_resources WHERE session_id=?1 AND kind=?2 AND resource_id='current'`, id, transaction.StaticAppCurrent); err != nil {
					return err
				}
			}
			b.Version = pub.Version
		} else {
			pub, err := transaction.PublishStaticPage(ctx, tx, page, time.Now())
			if err != nil {
				return err
			}
			b.Version = pub.Version
		}
		b.Published = id
		if b.FromIdea {
			if err := transaction.CompleteIdeaBuild(ctx, tx, w, b, source, def, page); err != nil {
				return err
			}
		}
		return transaction.StoreDomain(ctx, tx, w.ID, builderRole, b)
	})
	return b, err
}
