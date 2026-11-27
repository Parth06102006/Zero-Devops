package deployments

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/net/html"
)

var htmlBuilder = &Builder{Name: "html", Template: "static/Dockerfile.html.tmpl"}
var publicFilename = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_. ()-]*$`)
var errStaticDirectory = errors.New("referenced static path is a directory")

const maxPublicAssets = 4096
const maxStaticBytes = 64 << 20
const maxStaticDocumentBytes = 2 << 20
const maxStaticReferences = 32768
const bowerManifest = "bower.json"
const staticIndex = "index.html"
const staticCSS = ".css"
const staticHTM = ".htm"
const staticHTML = ".html"

func manifestlessHTML(app string, root map[string]bool) bool {
	return root[staticIndex] && !root["package.json"] && hasConfigFile(app, staticIndex)
}

//nolint:gocyclo,funlen // Walk validation, bounded reads, recursive parsing and deterministic rendering stay in one pass.
func renderHTMLSite(app, content string) (string, error) {
	included := map[string]bool{}
	queue := []string{staticIndex}
	queued := map[string]bool{staticIndex: true}
	bytesRead, references := 0, 0
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		full, err := staticLocalFile(app, rel)
		if err != nil {
			return "", err
		}
		if full == "" {
			continue
		}
		info, err := os.Stat(full)
		if err != nil {
			return "", err
		}
		ext := strings.ToLower(path.Ext(rel))
		if info.Size() > int64(maxStaticBytes-bytesRead) ||
			((ext == staticHTML || ext == staticHTM || ext == staticCSS) && info.Size() > maxStaticDocumentBytes) {
			return "", errors.New("automatic static site exceeds input limit; use an explicit recipe")
		}
		// The path is rooted and checked component-by-component by staticLocalFile.
		//nolint:gosec // G304: only validated regular files beneath the app root are read.
		data, err := os.ReadFile(full)
		if err != nil {
			return "", err
		}
		bytesRead += len(data)
		if bytesRead > maxStaticBytes {
			return "", errors.New("automatic static site exceeds input limit; use an explicit recipe")
		}
		included[rel] = true
		var refs []reference
		switch ext {
		case staticHTML, staticHTM:
			refs, err = htmlReferences(data)
			if err != nil {
				return "", fmt.Errorf("%s: %w", rel, err)
			}
		case staticCSS:
			refs = cssReferences(string(data))
		}
		references += len(refs)
		if references > maxStaticReferences {
			return "", errors.New("automatic static site exceeds reference limit; use an explicit recipe")
		}
		for _, ref := range refs {
			resolved, err := resolveStaticURL(rel, ref.value)
			if err != nil {
				return "", err
			}
			if resolved == "" {
				continue
			}
			if queued[resolved] {
				continue
			}
			full, err := staticLocalFile(app, resolved)
			directory := ref.navigation && errors.Is(err, errStaticDirectory)
			if directory {
				resolved = path.Join(resolved, staticIndex)
				if queued[resolved] {
					continue
				}
				full, err = staticLocalFile(app, resolved)
			}
			if err != nil {
				return "", err
			}
			if full == "" {
				if ref.optional || ref.navigation && (path.Ext(resolved) == "" || directory || directoryFormURL(ref.value)) {
					continue
				}
				return "", fmt.Errorf("referenced static file %q does not exist", resolved)
			}
			if len(queued) >= maxPublicAssets {
				return "", errors.New("automatic static site exceeds file limit; use an explicit recipe")
			}
			queued[resolved] = true
			queue = append(queue, resolved)
		}
	}
	groups := map[string][]string{}
	for rel := range included {
		dir := path.Dir(rel)
		groups[dir] = append(groups[dir], rel)
	}
	dirs := make([]string, 0, len(groups))
	for dir := range groups {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	var lines []string
	for _, dir := range dirs {
		args := groups[dir]
		sort.Strings(args)
		dest := path.Join("/usr/share/nginx/html", dir) + "/"
		data, err := json.Marshal(append(args, dest))
		if err != nil {
			return "", err
		}
		lines = append(lines, "COPY "+string(data))
	}
	return strings.Replace(content, "__PUBLIC_FILES__", strings.Join(lines, "\n"), 1), nil
}

type reference struct {
	value      string
	navigation bool
	optional   bool
}

const htmlHref = "href"
const htmlLink = "link"
const htmlSrc = "src"
const htmlSrcset = "srcset"
const cssURLPrefixLength = 4

//nolint:gocyclo // One token pass tracks inline CSS and resource attributes.
func htmlReferences(data []byte) ([]reference, error) {
	z := html.NewTokenizer(strings.NewReader(string(data)))
	var out []reference
	inStyle := false
	attrs := map[string][]string{
		"a": {htmlHref}, "area": {htmlHref}, htmlLink: {htmlHref}, "script": {htmlSrc},
		"img": {htmlSrc, htmlSrcset}, "source": {htmlSrc, htmlSrcset}, "video": {htmlSrc, "poster"},
		"audio": {htmlSrc}, "iframe": {htmlSrc}, "object": {"data"}, "embed": {htmlSrc},
		"form": {"action"}, "input": {htmlSrc, "formaction"}, "track": {htmlSrc},
	}
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt == html.TextToken && inStyle {
			out = append(out, cssReferences(string(z.Raw()))...)
		}
		if tt == html.EndTagToken {
			inStyle = false
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		name, hasAttrs := z.TagName()
		tag := string(name)
		inStyle = tag == "style"
		if !hasAttrs {
			continue
		}
		allowed := attrs[tag]
		var rel, link string
		var hasRel, hasLink bool
		for {
			k, v, more := z.TagAttr()
			if tag == "base" && string(k) == htmlHref {
				return nil, errors.New("base href is unsupported for automatic static publishing")
			}
			if tag == htmlLink && string(k) == "rel" && !hasRel {
				rel, hasRel = string(v), true
			}
			if string(k) == "style" {
				out = append(out, cssReferences(string(v))...)
			}
			if slicesContains(allowed, string(k)) {
				if string(k) == htmlSrcset {
					for _, item := range strings.Split(string(v), ",") {
						fields := strings.Fields(item)
						if len(fields) > 0 {
							out = append(out, reference{value: fields[0]})
						}
					}
				} else if tag == htmlLink {
					if !hasLink {
						link, hasLink = string(v), true
					}
				} else {
					out = append(out, reference{value: string(v), navigation: tag == "a" || tag == "area" || tag == "form"})
				}
			}
			if !more {
				break
			}
		}
		if link != "" {
			rels := strings.Fields(strings.ToLower(rel))
			optional := slicesContains(rels, "icon") && (len(rels) == 1 || len(rels) == 2 && slicesContains(rels, "shortcut"))
			out = append(out, reference{value: link, optional: optional})
		}
	}
	return out, nil
}
func slicesContains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}
func directoryFormURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && strings.HasSuffix(u.Path, "/")
}

func resolveStaticURL(from, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid static reference %q", raw)
	}
	if u.Scheme != "" || u.Host != "" {
		return "", nil
	}
	decoded, err := url.PathUnescape(u.EscapedPath())
	if err != nil {
		return "", fmt.Errorf("invalid escaped static reference %q", raw)
	}
	if decoded == "" {
		return "", nil
	}
	if strings.Contains(decoded, "\\") || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
		return "", fmt.Errorf("ambiguous separator in static reference %q", raw)
	}
	// Normalize against the browser's URL root, never the filesystem's parent directory.
	rooted := decoded
	if !strings.HasPrefix(decoded, "/") {
		rooted = "/" + path.Dir(from) + "/" + decoded
	}
	joined := strings.TrimPrefix(path.Clean(rooted), "/")
	if strings.HasSuffix(decoded, "/") {
		joined = path.Join(joined, staticIndex)
	}
	return joined, nil
}
func staticLocalFile(app, rel string) (string, error) {
	if path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("unsafe static path %q", rel)
	}
	parts := strings.Split(rel, "/")
	cur := app
	for i, p := range parts {
		if !publicFilename.MatchString(p) || privateStaticComponent(p) {
			return "", fmt.Errorf("unsafe static filename %q", rel)
		}
		cur = filepath.Join(cur, p)
		info, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("symlink in static path %q", rel)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", fmt.Errorf("non-directory in static path %q", rel)
		}
		if i == len(parts)-1 {
			if info.IsDir() {
				return "", fmt.Errorf("%w: %q", errStaticDirectory, rel)
			}
			if !info.Mode().IsRegular() {
				return "", fmt.Errorf("non-regular static file %q", rel)
			}
			if !publicStaticType(p) {
				return "", fmt.Errorf("static file type is not eligible for publication: %q", rel)
			}
			return cur, nil
		}
	}
	return "", nil
}

// References express intent, not permission to publish credentials or build manifests.
func privateStaticComponent(name string) bool {
	switch strings.ToLower(name) {
	case "credentials", "secrets", "private", "credentials.json", "secrets.json",
		"package.json", "package-lock.json", bowerManifest, "composer.json", "tsconfig.json":
		return true
	}
	return false
}

func publicStaticType(name string) bool {
	name = strings.ToLower(name)
	switch path.Ext(name) {
	case staticHTML, staticHTM, staticCSS, ".js", ".mjs", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".svg", ".ico",
		".woff", ".woff2", ".ttf", ".otf", ".eot", ".webmanifest", ".wav", ".mp3", ".ogg", ".m4a", ".cur",
		".mp4", ".webm", ".vtt", ".wasm", ".pdf", ".json":
		return true
	}
	return name == "robots.txt" || name == "sitemap.xml" || name == "browserconfig.xml"
}

// CSS extraction recognizes url() and @import while skipping comments and strings not in those constructs.
//
//nolint:gocyclo // A compact scanner handles comments, strings, url() and imports without interpreting CSS.
func cssReferences(s string) []reference {
	var out []reference
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], "/*") {
			if j := strings.Index(s[i+2:], "*/"); j >= 0 {
				i += j + 4
			} else {
				break
			}
			continue
		}
		if s[i] == '\'' || s[i] == '"' {
			q := s[i]
			i++
			for i < len(s) {
				if s[i] == '\\' {
					i += 2
					continue
				}
				if s[i] == q {
					i++
					break
				}
				i++
			}
			continue
		}
		if i+4 <= len(s) && strings.EqualFold(s[i:i+4], "url(") {
			v, next := cssFunction(s, i+cssURLPrefixLength)
			if next <= i {
				i++
				continue
			}
			if v != "" {
				out = append(out, reference{value: v})
			}
			i = next
			continue
		}
		if i+7 <= len(s) && strings.EqualFold(s[i:i+7], "@import") {
			i += 7
			for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
				i++
			}
			if i+4 <= len(s) && strings.EqualFold(s[i:i+4], "url(") {
				v, n := cssFunction(s, i+cssURLPrefixLength)
				if v != "" {
					out = append(out, reference{value: v})
				}
				i = n
				continue
			}
			if i < len(s) && (s[i] == '\'' || s[i] == '"') {
				v, n := cssString(s, i)
				out = append(out, reference{value: v})
				i = n
				continue
			}
		}
		i++
	}
	return out
}
func cssString(s string, i int) (string, int) {
	q := s[i]
	i++
	start := i
	var b strings.Builder
	for i < len(s) {
		if s[i] == '\\' && i+1 < len(s) {
			b.WriteString(s[start:i])
			b.WriteByte(s[i+1])
			i += 2
			start = i
			continue
		}
		if s[i] == q {
			b.WriteString(s[start:i])
			return b.String(), i + 1
		}
		i++
	}
	b.WriteString(s[start:])
	return b.String(), i
}
func cssFunction(s string, i int) (string, int) {
	for i < len(s) && (s[i] == ' ' || s[i] == '\n' || s[i] == '\t') {
		i++
	}
	if i < len(s) && (s[i] == '\'' || s[i] == '"') {
		v, n := cssString(s, i)
		for n < len(s) && s[n] != ')' {
			n++
		}
		return v, min(n+1, len(s))
	}
	start := i
	for i < len(s) && s[i] != ')' {
		i++
	}
	return strings.TrimSpace(s[start:i]), min(i+1, len(s))
}
