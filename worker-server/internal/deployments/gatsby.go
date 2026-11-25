package deployments

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var legacySharpVersion = regexp.MustCompile(`^0\.32\.\d+$`)

// Old Sharp releases need a native binding. Build it against distribution libvips
// in the disposable builder, not the old downloadable binary or arbitrary npm hooks.
func gatsbySharpBuild(app, recipe string) (string, error) {
	name := "package-lock.json"
	if hasConfigFile(app, "npm-shrinkwrap.json") {
		name = "npm-shrinkwrap.json"
	}
	path := filepath.Join(app, name)
	if err := requireContainedPath(app, path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return recipe, nil
		}
		return "", err
	}
	//nolint:gosec // Fixed lockfile names, contained by the validated checkout.
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	const maxLockBytes = 16 << 20
	var lock struct {
		Packages map[string]struct {
			Version, Resolved string
			HasInstallScript  bool
		} `json:"packages"`
	}
	if json.NewDecoder(io.LimitReader(f, maxLockBytes)).Decode(&lock) != nil {
		return recipe, nil
	}
	s := lock.Packages["node_modules/sharp"]
	if !s.HasInstallScript || !legacySharpVersion.MatchString(s.Version) || s.Resolved != "https://registry.npmjs.org/sharp/-/sharp-"+s.Version+".tgz" {
		return recipe, nil
	}
	// Gatsby's generated query engine loads glibc assets even after Sharp builds on musl.
	recipe = strings.Replace(recipe, "-alpine AS builder", "-trixie-slim AS builder", 1)
	const prep = `RUN apt-get update && apt-get install -y --no-install-recommends python3 make g++ pkg-config libvips-dev libheif-plugin-aomenc && \
    rm -rf /var/lib/apt/lists/* && \
    node /usr/local/lib/node_modules/npm/node_modules/node-gyp/bin/node-gyp.js rebuild --directory=node_modules/sharp --nodedir=/usr/local && \
    node -e "require('sharp')({create:{width:1,height:1,channels:3,background:'white'}}).avif().toBuffer()"`
	return strings.Replace(recipe, "COPY . .\n", prep+"\nCOPY . .\n", 1), nil
}
