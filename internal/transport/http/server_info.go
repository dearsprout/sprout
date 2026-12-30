package http

import (
	"net/http"
	"strconv"
	"strings"
)

const (
	apiVersion    = 1
	minIOSBuild   = 235
	minMacOSBuild = 3
)

type clientBuilds struct {
	IOS   int `json:"ios"`
	MacOS int `json:"macos"`
}

func serverInfoHandler(version string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, struct {
			Version    string       `json:"version"`
			APIVersion int          `json:"apiVersion"`
			MinClients clientBuilds `json:"minClients"`
		}{version, apiVersion, clientBuilds{minIOSBuild, minMacOSBuild}})
	}
}

// Only expose a recognized platform and a numeric build to diagnostics.
// The header is self-reported and conveys no authority.
func clientBuild(r *http.Request) string {
	raw, ok := singleHeader(r, "Sprout-Client")
	platform, build, _ := strings.Cut(raw, "/")
	if !ok || len(build) > 10 || (platform != "ios" && platform != "macos") {
		return ""
	}
	n, err := strconv.ParseUint(build, 10, 32)
	if err != nil || n == 0 {
		return ""
	}
	return raw
}
