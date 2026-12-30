package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type MusicRunner interface {
	Run(context.Context, *auth.Credential, []string, func(string, string)) ([]byte, error)
}

func ValidSignInURL(raw string, v auth.Credential) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || len(raw) > 2048 || strings.Contains(raw, v.Secret) {
		return false
	}
	if strings.Contains(strings.ToLower(u.Fragment), "token") || strings.Contains(strings.ToLower(u.Path), "token") {
		return false
	}
	if u.Host != "music.163.com" && !strings.HasSuffix(u.Host, ".music.163.com") && u.Host != "163cn.tv" {
		return false
	}
	for k := range u.Query() {
		if strings.Contains(strings.ToLower(k), "token") {
			return false
		}
	}
	return true
}
func (p *Client) VerifyMusic(ctx context.Context, v auth.Credential) error {
	if !manifest.ValidID.MatchString(v.AppID) {
		return auth.Rejected("请检查应用 ID")
	}
	// Let the official tool sign a request. Only an actual login link proves
	// that the platform accepted this application. Never save the probe session.
	probe, cancel := context.WithCancel(ctx)
	defer cancel()
	accepted := false
	_, err := p.Music.Run(probe, &v, []string{"login"}, func(state, link string) {
		if state == "pending" && ValidSignInURL(link, v) {
			accepted = true
			cancel()
		}
	})
	if accepted {
		return nil
	}
	if errors.Is(err, cc.ErrCredentialRejected) {
		return auth.Rejected("应用 ID 或私钥不正确，请检查是否来自同一应用")
	}
	if errors.Is(err, cc.ErrMusicRuntime) {
		return cc.ErrMusicRuntime
	}
	return cc.ErrProviderUnreachable
}

type musicArgs struct {
	Query, Type, Name, SongID, PlaylistID string
	Offset, Limit                         int
}

func (a musicArgs) command(cmd string) ([]string, string) {
	var args []string
	kind := "song"
	switch cmd {
	case "search":
		kind = a.Type
		args = []string{"search", a.Type, "--keyword", a.Query}
	case "daily":
		args = []string{"recommend", "daily"}
	case "liked":
		args = []string{"user", "favorite"}
	case "recent":
		args = []string{"user", "history"}
	case "playlists":
		kind = "playlist"
		if a.Type == "" {
			a.Type = "created"
		}
		args = []string{"playlist", a.Type}
	case "playlist":
		args = []string{"playlist", "tracks", "--playlistId", a.PlaylistID}
	case "like", "unlike", "lyrics":
		args = []string{"song", map[string]string{"like": "like", "unlike": "dislike", "lyrics": "lyric"}[cmd], "--songId", a.SongID}
	case "create_playlist":
		kind = "playlist"
		args = []string{"playlist", "create", "--playlistName", a.Name}
	case "add_song", "remove_song":
		args = []string{"playlist", map[string]string{"add_song": "add", "remove_song": "remove"}[cmd], "--playlistId", a.PlaylistID, "--songIds", a.SongID}
	case "delete_playlist":
		args = []string{"playlist", "delete", "--playlistId", a.PlaylistID}
	}
	intent := map[string]string{"search": "搜索音乐 " + a.Query, "daily": "查看每日推荐", "liked": "查看喜欢的歌", "recent": "查看最近播放", "playlists": "查看我的歌单", "playlist": "查看歌单歌曲", "like": "收藏歌曲", "unlike": "取消收藏", "lyrics": "查看歌词", "create_playlist": "新建歌单 " + a.Name, "add_song": "添加歌曲", "remove_song": "移除歌曲", "delete_playlist": "删除歌单"}[cmd]
	return append(args, "--userInput", intent), kind
}

func (p *Client) Playlist(ctx context.Context, in Command, v *auth.Credential) (json.RawMessage, error) {
	a := musicArgs{Limit: 10}
	_ = json.Unmarshal(in.Arguments, &a)
	args, kind := a.command(in.Command)
	raw, err := p.Music.Run(ctx, v, args, nil)
	if err != nil {
		if errors.Is(err, cc.ErrConnect) {
			p.Mu.Lock()
			if current, e := p.File.Load(); e == nil && current.Revision == v.Revision {
				current.Session = nil
				_ = p.File.Save(current)
			}
			p.Mu.Unlock()
		}
		if !strings.HasSuffix(in.Method, ".read") && errors.Is(err, cc.ErrProviderUnreachable) {
			return nil, cc.ErrInvocationUnknown
		}
		return nil, err
	}
	p.Mu.Lock()
	if current, e := p.File.Load(); e == nil && current.Revision == v.Revision {
		err = p.File.Save(*v)
	} else {
		err = cc.ErrConnect
	}
	p.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	return musicOutput(raw, kind, a, in)
}

var numericMusicID = regexp.MustCompile("^[1-9][0-9]{0,18}$")

func musicOutput(raw []byte, kind string, a musicArgs, in Command) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var result any
	if dec.Decode(&result) != nil {
		return nil, cc.ErrProviderUnreachable
	}
	rows := []map[string]any{}
	out := map[string]any{}
	var visit func(any, int)
	visit = func(v any, depth int) {
		if depth > 8 {
			return
		}
		switch x := v.(type) {
		case []any:
			for _, item := range x {
				visit(item, depth+1)
			}
		case map[string]any:
			if x["visible"] == false {
				return
			}
			if in.Command == "lyrics" {
				if lyric, ok := x["lyric"].(string); ok {
					out["lyrics"] = guard.ShortText(1200, lyric)
				}
			}
			original := fmt.Sprint(x["originalId"])
			encrypted := fmt.Sprint(x["encryptedId"])
			if encrypted == "<nil>" {
				encrypted = fmt.Sprint(x["id"])
			}
			usable := musicRef.MatchString(encrypted) || kind == "playlist" && numericMusicID.MatchString(encrypted)
			if numericMusicID.MatchString(original) || usable {
				r := map[string]any{}
				copyValues(r, x, "name title artistName songName albumName playlistName trackCount")
				if numericMusicID.MatchString(original) {
					r["url"] = "https://music.163.com/#/" + kind + "?id=" + original
				}
				if usable {
					r[kind+"Id"] = encrypted
				}
				if artists, ok := x["artists"].([]any); ok {
					names := []string{}
					for _, artist := range artists[:min(8, len(artists))] {
						if ar, ok := artist.(map[string]any); ok {
							if name, ok := ar["name"].(string); ok {
								names = append(names, guard.ShortText(80, name))
							}
						}
					}
					r["artists"] = names
				}
				rows = append(rows, r)
				return
			}
			for _, k := range strings.Fields("data result items list records songs song songList dailySongs playlists playlist tracks albums artists resources lrc") {
				if y := x[k]; y != nil {
					visit(y, depth+1)
				}
			}
		}
	}
	visit(result, 0)
	end := min(len(rows), a.Offset+a.Limit)
	out["items"] = rows[min(a.Offset, end):end]
	if end < len(rows) {
		out["nextOffset"] = end
	}
	if in.Method != "music.read" {
		out["success"] = true
	}
	return json.Marshal(out)
}

var musicRef = regexp.MustCompile("^[a-fA-F0-9]{32}$")
