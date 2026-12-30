package skins

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	data "github.com/dearsprout/sprout/internal/features/skins/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type Store interface {
	SkinState(context.Context) (data.State, error)
	CommitSkin(context.Context, data.State, string, *workdata.Work, *data.Card) error
}
type Installer interface {
	Install(string, map[string][]byte, func() error) error
}
type ParsePackage func(root fs.FS, id, source string) (*Package, error)
type Sources struct {
	Changed  func() bool
	Scan     func(ParsePackage, func(string, string, error)) map[string]*Package
	Drafts   func(id string) fs.FS
	Instance Installer
	Logger   *slog.Logger
}

type View struct {
	Revision  int64          `json:"revision"`
	Selection data.Selection `json:"selection"`
	Skins     []Skin         `json:"skins"`
}
type Change struct {
	SkinID       *string
	BubbleSource *string
	BubbleColor  *string
}
type ChangeResult struct {
	Before data.Selection `json:"before"`
	After  data.Selection `json:"after"`
}

type Service struct {
	store        Store
	src          Sources
	reload       sync.Mutex
	cache        map[string]*Package
	rejected     map[string]string
	builtin      map[string]bool
	mu           sync.RWMutex
	packages     map[string]*Package
	list         []Skin
	digest       string
	labels       string
	termsChanged chan struct{}
}

func New(ctx context.Context, store Store, src Sources) (*Service, error) {
	if src.Logger == nil {
		src.Logger = slog.Default()
	}
	s := &Service{store: store, src: src, termsChanged: make(chan struct{})}
	if err := s.Refresh(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) Watch(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	retry := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.src.Changed != nil && !s.src.Changed() && !retry {
				continue
			}
			err := s.Refresh(ctx)
			retry = err != nil
			if err != nil && ctx.Err() == nil {
				s.src.Logger.WarnContext(ctx, "skin refresh failed", telemetry.FailureAt("skins.refresh", err))
			}
		}
	}
}

func (s *Service) Refresh(ctx context.Context) error {
	s.reload.Lock()
	defer s.reload.Unlock()
	return s.refresh(ctx, nil, "", "")
}

func (s *Service) refresh(ctx context.Context, work *workdata.Work, installID, wantDigest string) error {
	cache := map[string]*Package{}
	rejected := map[string]string{}
	builtin := map[string]bool{"classic": true}
	packages := s.src.Scan(func(root fs.FS, id, source string) (*Package, error) {
		if source == "builtin" {
			builtin[strings.ToLower(id)] = true
		}
		files, digest, err := ReadFiles(root, id)
		if err != nil {
			return nil, err
		}
		key := source + "/" + id
		p := s.cache[key]
		if p == nil || p.Fingerprint != digest {
			p, err = Parse(id, source, digest, files)
			if err != nil {
				return nil, err
			}
		}
		cache[key] = p
		return p, nil
	}, func(source, id string, err error) {
		key := source + "/" + id
		rejected[key] = err.Error()
		if s.rejected[key] != err.Error() {
			s.src.Logger.WarnContext(ctx, "skipping invalid skin", "source", source, telemetry.FailureAt("skins.load", err))
		}
	})
	if installID != "" {
		if p := cache["instance/"+installID]; p == nil || p.Fingerprint != wantDigest {
			return fmt.Errorf("安装后未能校验皮肤 %s", installID)
		}
	}
	if packages["classic"] == nil {
		packages["classic"] = &Package{Skin: Skin{
			Details: Details{ID: "classic", Name: "默认", Version: "1.0.0"},
			Source:  "builtin", Fingerprint: fmt.Sprintf("%x", sha256.Sum256([]byte("classic:"+rendererVersion))),
		}}
	}
	list := make([]Skin, 0, len(packages))
	for _, p := range packages {
		list = append(list, p.Skin)
	}
	slices.SortFunc(list, func(a, b Skin) int {
		if a.ID == "classic" && b.ID != "classic" {
			return -1
		}
		if b.ID == "classic" && a.ID != "classic" {
			return 1
		}
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	h := sha256.New()
	for _, p := range list {
		fmt.Fprintln(h, p.Source, p.ID, p.Fingerprint)
	}
	digest := fmt.Sprintf("%x", h.Sum(nil))
	s.cache, s.builtin, s.rejected = cache, builtin, rejected
	if digest == s.digest && installID == "" {
		return nil
	}

	// A directory change invalidates outstanding choice revisions, including
	// across restarts. Do not hold the read lock while decoding packages.
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.store.SkinState(ctx)
	if err != nil {
		return err
	}
	if state.Catalog != digest || installID != "" {
		state.Catalog = digest
		if err = s.store.CommitSkin(ctx, state, "", work, nil); err != nil {
			return err
		}
	}
	s.packages, s.list, s.digest = packages, list, digest
	s.publishTerms(s.view(state).Selection.SkinID)
	return nil
}

func (s *Service) view(state data.State) View {
	sel := state.Selection
	if s.packages[sel.SkinID] == nil {
		sel.SkinID = "classic"
	}
	return View{state.Revision, sel, s.list}
}

func (s *Service) List(ctx context.Context) (View, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, err := s.store.SkinState(ctx)
	if err != nil {
		return View{}, err
	}
	return s.view(state), nil
}

func (s *Service) Asset(id, fingerprint, file string) (Asset, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.packages[id]
	if p == nil || p.Fingerprint != fingerprint {
		return Asset{}, false
	}
	asset, ok := p.assets[file]
	return asset, ok
}

var hexColor = regexp.MustCompile(`^#[a-fA-F0-9]{6}$`)

func (s *Service) Select(ctx context.Context, revision *int64, id, source *string) (View, error) {
	view, _, err := s.Set(ctx, revision, Change{SkinID: id, BubbleSource: source}, nil)
	return view, err
}

func (s *Service) Set(ctx context.Context, rev *int64, c Change, work *workdata.Work) (View, ChangeResult, error) {
	var empty ChangeResult
	if (rev == nil && work == nil) || (rev != nil && *rev < 0) || c == (Change{}) {
		return View{}, empty, record.ErrInvalid
	}
	if id := c.SkinID; id != nil && !validID.MatchString(*id) {
		return View{}, empty, record.ErrInvalid
	}
	if source := c.BubbleSource; source != nil && *source != "skin" && *source != "avatar" && *source != "custom" {
		return View{}, empty, record.ErrInvalid
	}
	if c.BubbleColor != nil && !hexColor.MatchString(*c.BubbleColor) {
		return View{}, empty, record.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.store.SkinState(ctx)
	if err != nil {
		return View{}, empty, err
	}
	if rev != nil && current.Revision != *rev {
		return View{}, empty, record.ErrConflict
	}
	before := s.view(current).Selection
	next := current
	if id := c.SkinID; id != nil {
		if s.packages[*id] == nil {
			return View{}, empty, record.ErrNotFound
		}
		if *id != current.SkinID {
			next.SkinID = *id
			next.BubbleSource = "skin"
		}
	}
	if c.BubbleSource != nil {
		next.BubbleSource = *c.BubbleSource
	}
	var color string
	if c.BubbleColor != nil {
		color = strings.ToLower(*c.BubbleColor)
		next.Override(color)
	}
	after := s.view(next).Selection
	var card *data.Card
	if work != nil && before.SkinID != after.SkinID {
		card = &data.Card{
			SkinID: after.SkinID, Name: s.packages[after.SkinID].Name,
			PreviousSkinID: before.SkinID, PreviousName: s.packages[before.SkinID].Name,
			PreviousBubbleSource: before.BubbleSource,
		}
	}
	if next != current || color != "" {
		if err = s.store.CommitSkin(ctx, next, color, work, card); err != nil {
			return View{}, empty, err
		}
		next.Revision++
		s.publishTerms(after.SkinID)
	}
	return s.view(next), ChangeResult{before, after}, nil
}

func (s *Service) Save(ctx context.Context, id string, work *workdata.Work) (SaveResult, error) {
	s.reload.Lock()
	defer s.reload.Unlock()
	if s.builtin[strings.ToLower(id)] {
		return SaveResult{}, fmt.Errorf("不能覆盖内置皮肤 %s，请更换目录名和 manifest.json 的 id", id)
	}
	if !validID.MatchString(id) {
		return SaveResult{}, errSkinID
	}
	files, _, err := ReadFiles(s.src.Drafts(id), id)
	if err != nil {
		return SaveResult{}, err
	}
	pkg, err := parseDraft(id, files)
	if err != nil {
		return SaveResult{}, err
	}
	if err = ctx.Err(); err != nil {
		return SaveResult{}, err
	}
	if err = s.src.Instance.Install(id, files, func() error { return s.refresh(ctx, work, id, pkg.Fingerprint) }); err != nil {
		var pathError *fs.PathError
		if errors.As(err, &pathError) || errors.Is(err, fs.ErrInvalid) {
			return SaveResult{}, fmt.Errorf("无法安装 %s，请检查实例皮肤目录权限和符号链接", id)
		}
		return SaveResult{}, err
	}
	return SaveResult{Installed: id, DuplicateIcons: pkg.duplicateIcons()}, nil
}
