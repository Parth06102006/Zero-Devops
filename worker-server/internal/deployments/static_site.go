package deployments

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var htmlBuilder = &Builder{Name: "html", Template: "static/Dockerfile.html.tmpl"}
var publicFilename = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_. ()-]*$`)

const maxPublicAssets = 4096
const staticReadme = "README"
const staticLicence = "LICENCE" //nolint:misspell // British spelling used in license filenames.
const netlifyConfig = "netlify.toml"

var publicDirs = strings.Fields("assets audio css favicon fonts help images img js media meta photos pictures scripts sounds style styles vendor")

func manifestlessHTML(app string, root map[string]bool) bool {
	return root["index.html"] && !root["package.json"] && hasConfigFile(app, "index.html")
}

// Never infer a public webroot for mixed source trees. Directories are checked
// recursively even when their name is conventional; dotfiles are never copied.
func staticAsset(app, path string, e fs.DirEntry) (bool, error) {
	name := e.Name()
	if strings.HasPrefix(name, ".") {
		if e.IsDir() {
			return false, filepath.SkipDir
		}
		return false, nil
	}
	lower := strings.ToLower(name)
	ext := filepath.Ext(lower)
	if e.Type().IsRegular() && strings.HasPrefix(name, "_") && (ext == ".scss" || ext == ".sass") {
		return false, nil
	}
	if !publicFilename.MatchString(name) || e.Type()&fs.ModeSymlink != 0 {
		return false, fmt.Errorf("unsafe static asset name %q", name)
	}
	if e.IsDir() {
		if filepath.Dir(path) == app && !slices.Contains(publicDirs, name) {
			return false, fmt.Errorf("not a standalone static site: unexpected directory %q", name)
		}
		return false, nil
	}
	if !e.Type().IsRegular() {
		return false, fmt.Errorf("non-regular static asset %q", name)
	}
	return staticFile(filepath.Dir(path) == app, name, lower, ext)
}

func staticFile(root bool, name, lower, ext string) (bool, error) {
	if strings.HasSuffix(lower, ".js.map") || strings.HasSuffix(lower, ".css.map") || strings.HasSuffix(lower, ".mjs.map") {
		return false, nil
	}
	switch ext {
	case ".html", ".css", ".js", ".mjs", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".svg", ".ico",
		".woff", ".woff2", ".ttf", ".otf", ".eot", ".webmanifest", ".wav", ".mp3", ".ogg", ".m4a", ".cur":
		return true, nil
	case ".md", ".scss", ".sass", ".psd":
		return false, nil
	}
	if root {
		switch name {
		case "robots.txt", "sitemap.xml":
			return true, nil
		case netlifyConfig:
			return false, nil
		}
	}
	switch name {
	case "CNAME", "Rakefile":
		return false, nil
	}
	switch strings.ToUpper(name) {
	case "LICENSE", "LICENSE.TXT", staticLicence, staticLicence + ".TXT", staticReadme, "README.TXT":
		return false, nil
	}
	return false, fmt.Errorf("not a standalone static site: unexpected file %q", name)
}

func renderHTMLSite(app, content string) (string, error) {
	groups := map[string][]string{}
	count := 0
	err := filepath.WalkDir(app, func(path string, e fs.DirEntry, err error) error {
		if err != nil || path == app {
			return err
		}
		include, err := staticAsset(app, path, e)
		if err != nil || !include {
			return err
		}
		count++
		if count > maxPublicAssets {
			return errors.New("automatic static site exceeds file limit; use an explicit recipe")
		}
		rel, err := filepath.Rel(app, path)
		if err != nil {
			return err
		}
		dir := filepath.Dir(rel)
		groups[dir] = append(groups[dir], filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", err
	}
	dirs := make([]string, 0, len(groups))
	for dir := range groups {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	var lines []string
	for _, dir := range dirs {
		args := groups[dir]
		args = append(args, filepath.ToSlash(filepath.Join("/usr/share/nginx/html", dir))+"/")
		data, err := json.Marshal(args)
		if err != nil {
			return "", err
		}
		lines = append(lines, "COPY "+string(data))
	}
	return strings.Replace(content, "__PUBLIC_FILES__", strings.Join(lines, "\n"), 1), nil
}
