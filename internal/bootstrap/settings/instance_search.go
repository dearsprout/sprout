package settings

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func (v *settingsView) searchSettings() {
	catalog := v.current.catalog
	for i, def := range catalog.SearchSources() {
		info := catalog.SearchInfo(def.ID)
		id := def.ID
		if !info.Builtin {
			id = fmt.Sprintf("custom%d", i+1)
		}
		add := func(key string, value any) *setting {
			f := v.add("search", "search."+id+"."+key, "", value)
			root, _, _ := strings.Cut(key, ".")
			if src := info.Fields[root]; src != "" {
				f.Source = src
			}
			f.NeedsRestart = false
			if info.Workspace {
				f.Reason = "工作区覆盖了该来源，请手工修改工作区搜索配置文件。"
			} else if !info.Editable {
				f.Reason = "此来源没有可修订的内置定义，请手工修改实例搜索配置文件。"
			}
			return f
		}
		add("enabled", def.Active()).allow("搜索来源 "+id+" 启用状态", "true 或 false", info.Defaults.Active(), typed(func(bool) bool { return true }))
		add("weight", def.Weight).allow("搜索来源 "+id+" 权重", "大于 0 且不超过 100 的数字", info.Defaults.Weight, typed(func(n float64) bool { return n > 0 && n <= 100 }))
		add("engine", def.Engine)
		add("timeout", def.Timeout.String())
		add("quota", def.Quota.Monthly)
		add("rate", def.Rate)
		hidden := func(key string, present bool) {
			f := add(key, nil)
			f.Configured = &present
		}
		hidden("secret", def.Secret != "")
		if slices.ContainsFunc(def.Verticals, func(s string) bool {
			return !slices.Contains([]string{"news", "general", "tech", "code", "research", "science", "reference", "finance", "weather", "sports"}, s)
		}) {
			hidden("verticals", true)
		} else {
			add("verticals", def.Verticals)
		}
		// The parser constrains these options to numeric ranges or fixed
		// vocabularies. The address and free-form engine selection stay private.
		p := def.Params
		hidden("params.url", p.URL != "")
		hidden("params.engines", p.Engines != "")
		for k, val := range map[string]string{"topic": p.Topic, "news_time_range": p.NewsTimeRange, "timespan": p.Timespan, "language": p.Language} {
			if val != "" {
				add("params."+k, val)
			}
		}
		if len(p.SourceLang) > 0 {
			add("params.sourcelang", p.SourceLang)
		}
		if p.NewsMinResults != nil {
			add("params.news_min_results", *p.NewsMinResults)
		}
	}
}

// Keep all writes rooted in the instance. Never follow a source symlink,
// overwrite a new definition, or synthesize a destination from tool input.
func (s Instance) saveSearch(ctx context.Context, c settingChange) error {
	old := c.view.current
	cfg := old.Routes.Config
	parts := strings.Split(c.item.path, ".")
	id, key := parts[1], parts[2]
	info := old.catalog.SearchInfo(id)
	if !info.Editable {
		return record.ErrConflict
	}
	want := info.Defaults.Clone()
	for _, def := range old.catalog.SearchSources() {
		if def.ID == id {
			want = def
			break
		}
	}
	switch key {
	case "enabled":
		enabled := c.display.(bool)
		want.Enabled = &enabled
		if c.value == nil {
			want.Enabled = info.Defaults.Enabled
		}
	case "weight":
		want.Weight = c.display.(float64)
	default:
		return record.ErrInvalid
	}
	lock, err := lockConfig(cfg, cfg.ConfigRevision)
	if err != nil {
		return err
	}
	defer lock.Close()
	home, err := os.OpenRoot(cfg.Home)
	if err != nil {
		return err
	}
	defer home.Close()
	for _, dir := range []string{"extensions", "extensions/search-sources"} {
		if err = home.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if st, e := home.Lstat(dir); e != nil || !st.IsDir() {
			return record.ErrConflict
		}
	}
	root, err := home.OpenRoot("extensions/search-sources")
	if err != nil {
		return err
	}
	defer root.Close()
	name := id + ".yaml"
	raw := []byte("id: " + id + "\namends: " + id + "\n")
	var locked *os.File
	if info.InstanceDigest != [32]byte{} {
		locked, err = root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return record.ErrConflict
		}
		defer locked.Close()
		st, e := locked.Stat()
		if e != nil || !st.Mode().IsRegular() || st.Size() > 256<<10 || syscall.Flock(int(locked.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return record.ErrConflict
		}
		raw, err = io.ReadAll(io.LimitReader(locked, 256<<10+1))
		if err != nil || sha256.Sum256(raw) != info.InstanceDigest {
			return record.ErrConflict
		}
	}
	edited, err := config.EditSetting(raw, []string{key}, c.value)
	if err != nil {
		return err
	}
	temp := ".amend-" + record.NewID()
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	if _, err = f.Write(edited); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return s.Catalogs.UpdateSearch(old, want, edited, func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if _, e := lock.read(); e != nil {
			return e
		}
		if locked == nil {
			return root.Link(temp, name)
		}
		current, e := root.Lstat(name)
		previous, statErr := locked.Stat()
		if e != nil || statErr != nil || !os.SameFile(current, previous) || current.Size() != int64(len(raw)) {
			return record.ErrConflict
		}
		data := make([]byte, len(raw))
		if _, e = locked.ReadAt(data, 0); e != nil || sha256.Sum256(data) != info.InstanceDigest {
			return record.ErrConflict
		}
		return root.Rename(temp, name)
	})
}
