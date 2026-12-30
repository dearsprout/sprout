package connector

import (
	"regexp"
	"slices"
	"strings"
)

var musicPlaylist = regexp.MustCompile("^[1-9][0-9]{0,18}$")
var musicID = regexp.MustCompile("^[a-fA-F0-9]{32}$")

var musicOperations = map[string]operation{
	"search": service(serviceRule{required: "query type", optional: "offset limit", check: func(f fields) bool {
		return f.query() && !strings.HasPrefix(f.text("query"), "-") && slices.Contains([]string{"song", "playlist", "artist", "album"}, f.text("type"))
	}}),
	"daily":  paged(),
	"liked":  paged(),
	"recent": paged(),
	"playlists": service(serviceRule{optional: "type offset limit", check: func(f fields) bool {
		return f["type"] == nil || slices.Contains([]string{"created", "collected"}, f.text("type"))
	}}),
	"create_playlist": service(serviceRule{required: "name", check: func(f fields) bool {
		return f.line("name", 40) && !strings.HasPrefix(f.text("name"), "-") && !privateQuery.MatchString(f.text("name"))
	}}),
	"playlist":        musicRef("playlistId", "offset limit"),
	"delete_playlist": musicRef("playlistId", ""),
	"like":            musicRef("songId", ""),
	"unlike":          musicRef("songId", ""),
	"lyrics":          musicRef("songId", ""),
	"add_song":        musicRef("songId playlistId", ""),
	"remove_song":     musicRef("songId playlistId", ""),
}

func musicRef(req, opt string) operation {
	return service(serviceRule{required: req, optional: opt, check: func(f fields) bool {
		return (f["songId"] == nil || musicID.MatchString(f.text("songId"))) && (f["playlistId"] == nil || musicID.MatchString(f.text("playlistId")) || musicPlaylist.MatchString(f.text("playlistId")))
	}, message: "请使用搜索或列表返回的标识 " + req + "，不要使用播放网址中的数字"})
}
