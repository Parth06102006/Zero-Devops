package deployments

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

func nodeRecipe(b *Builder) bool {
	switch b.Template {
	case nodeBuilder.Template, nextjsBuilder.Template, nuxtBuilder.Template, remixBuilder.Template, sveltekitBuilder.Template, tanstackStartBuilder.Template:
		return true
	}
	return b != htmlBuilder && strings.HasPrefix(b.Template, "static/")
}

func renderNodeManifest(app, owner, pm, content string) (string, error) {
	lock, err := lockedManager(owner)
	if err != nil {
		return "", err
	}
	manifest := pmManifestCopies[pm]
	if pm == pkgManagerNPM {
		manifest = "COPY package*.json ./"
		if hasConfigFile(owner, "npm-shrinkwrap.json") {
			manifest = "COPY package.json npm-shrinkwrap.json ./"
		}
	}
	if owner != app {
		content = strings.Replace(content, manifest, "COPY . .", 1)
		content = strings.ReplaceAll(content, `CMD ["pnpm", "run", "start"]`, `CMD ["npm", "run", "start"]`)
	}
	if lock == "" && pm != pkgManagerNPM {
		content = strings.ReplaceAll(content, manifest, "COPY package.json ./")
		content = strings.ReplaceAll(content, " install --frozen-lockfile --ignore-scripts", " install --ignore-scripts")
	}
	// shortcut: direct archives in locked standalone apps only, extend once workspace archive ownership is modeled.
	if pm == pkgManagerPNPM && lock == pm && owner == app && !hasConfigFile(owner, "pnpm-workspace.yaml") {
		return renderPNPMTarballs(app, content)
	}
	return content, nil
}

func lockedManager(dir string) (string, error) {
	manager := ""
	for _, entry := range packageManagers {
		file := filepath.Join(dir, entry.lockFile)
		info, err := os.Lstat(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("invalid lockfile %s: expected a regular file", file)
		}
		if manager != "" && manager != entry.name {
			return "", fmt.Errorf("conflicting package-manager lockfiles in %s", dir)
		}
		manager = entry.name
	}
	return manager, nil
}

func nodeManager(dir string) (string, bool, error) {
	pkg, err := readPackageJSON(dir)
	if err != nil {
		return "", false, err
	}
	pm, err := lockedManager(dir)
	if err != nil {
		return "", false, err
	}
	locked := pm != ""
	if pkg.PackageManager != "" {
		declared, _, _ := strings.Cut(pkg.PackageManager, "@")
		if _, ok := pmInstallCommands[declared]; !ok {
			return "", false, fmt.Errorf("unsupported packageManager %q", declared)
		}
		if locked && pm != declared {
			return "", false, fmt.Errorf("packageManager %s conflicts with %s lockfile", declared, pm)
		}
		pm = declared
	}
	if pm == "" {
		pm = pkgManagerNPM
	}
	return pm, locked, nil
}

// Match workspace globs a component at a time; ** spans zero or more directories.
func workspaceMatch(pattern, rel string) (bool, error) {
	states := map[int]bool{0: true}
	parts := strings.Split(rel, "/")
	for _, p := range strings.Split(strings.TrimPrefix(pattern, "./"), "/") {
		next := map[int]bool{}
		for i := range states {
			if p == "**" {
				for j := i; j <= len(parts); j++ {
					next[j] = true
				}
			} else if i < len(parts) {
				ok, err := path.Match(p, parts[i])
				if err != nil {
					return false, err
				}
				if ok {
					next[i+1] = true
				}
			}
		}
		states = next
	}
	return states[len(parts)], nil
}

func workspacePatterns(dir string) ([]string, error) {
	file := filepath.Join(dir, "pnpm-workspace.yaml")
	if _, err := os.Lstat(file); err == nil {
		if err := requireContainedPath(dir, file); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(file) //nolint:gosec // Fixed workspace filename checked for containment above.
		if err != nil {
			return nil, err
		}
		var doc struct {
			Packages []string `yaml:"packages"`
		}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, err
		}
		if doc.Packages == nil {
			return []string{"**"}, nil
		}
		return doc.Packages, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	file = filepath.Join(dir, "package.json")
	if _, err := os.Lstat(file); os.IsNotExist(err) {
		return nil, nil
	}
	if err := requireContainedPath(dir, file); err != nil {
		return nil, err
	}
	pkg, err := readPackageJSON(dir)
	if err != nil {
		return nil, err
	}
	if len(pkg.Workspaces) == 0 {
		return nil, nil
	}
	var patterns []string
	if err = json.Unmarshal(pkg.Workspaces, &patterns); err == nil {
		return patterns, nil
	}
	var obj struct {
		Packages []string `json:"packages"`
	}
	err = json.Unmarshal(pkg.Workspaces, &obj)
	return obj.Packages, err
}

func nodeWorkspace(repo, app string) (string, error) {
	if err := requireContainedPath(repo, app); err != nil {
		return "", err
	}
	if pm, err := lockedManager(app); err != nil || pm != "" {
		return app, err
	}
	for dir := app; dir != repo; {
		dir = filepath.Dir(dir)
		if err := requireContainedPath(repo, dir); err != nil {
			return "", err
		}
		patterns, err := workspacePatterns(dir)
		if err != nil {
			return "", err
		}
		rel, err := filepath.Rel(dir, app)
		if err != nil {
			return "", err
		}
		member := false
		for _, p := range patterns {
			exclude := strings.HasPrefix(p, "!")
			ok, err := workspaceMatch(strings.TrimPrefix(p, "!"), filepath.ToSlash(rel))
			if err != nil {
				return "", err
			}
			if ok && exclude {
				member = false
				break
			}
			member = member || ok
		}
		if member {
			if _, err := workspaceIgnore(dir, app); err != nil {
				return "", err
			}
			return dir, nil
		}
	}
	return app, nil
}

// Reuse the framework's runtime stage, but install/build from the owning workspace.
func workspaceRecipe(owner, app, pm, content string) (string, error) {
	rel, err := filepath.Rel(owner, app)
	if err != nil || !safeBuildPath.MatchString(rel) || strings.HasPrefix(rel, "..") {
		return "", errors.New("unsupported workspace application path")
	}
	rel = filepath.ToSlash(rel)
	target := "/app/" + rel
	split := strings.LastIndex(content, "\nFROM ")
	if split < 0 {
		return "", errors.New("expected a multi-stage Node workspace recipe")
	}
	first, last := content[:split], content[split+len("\nFROM "):]
	if !strings.Contains(first, "COPY package*.json ./") || !strings.Contains(first, "COPY . .") {
		return "", errors.New("unsupported Node workspace recipe")
	}
	build := "RUN npm run build"
	rootPkg, err := readPackageJSON(owner)
	if err != nil {
		return "", err
	}
	if hasDep(rootPkg, "turbo") && hasConfigFile(owner, "turbo.json") {
		exec := map[string]string{pkgManagerNPM: "npx --no-install", pkgManagerPNPM: "pnpm exec", pkgManagerBun: "bun run", pkgManagerYarn: pkgManagerYarn}[pm]
		build = "RUN " + exec + " turbo run build --filter=./" + rel + "\nWORKDIR " + target
	} else {
		build = "WORKDIR " + target + "\n" + build
	}
	first = strings.Replace(first, "COPY . .\n", "", 1)
	first = strings.Replace(first, "RUN npm run build", build, 1)
	first = strings.ReplaceAll(first, "mkdir -p /app/public", "mkdir -p public")
	last = strings.ReplaceAll(last, "COPY --from=builder /app/", "COPY --from=builder "+target+"/")
	if strings.Contains(last, "RUN npm ci --ignore-scripts --omit=dev") {
		if pm != pkgManagerPNPM {
			return "", fmt.Errorf("dynamic workspace dependency packaging for %s is not supported by this recipe", pm)
		}
		first += "\nWORKDIR /app\nRUN npm_config_ignore_scripts=true pnpm --filter ./" + rel + " deploy --legacy --prod /zd-package\n"
		last = strings.Replace(last, "COPY package*.json ./\nRUN npm ci --ignore-scripts --omit=dev",
			"COPY --from=builder /zd-package/node_modules ./node_modules\nCOPY --from=builder "+target+"/package.json ./", 1)
		last = strings.ReplaceAll(last, `CMD ["npm", "start"]`, `CMD ["npm", "run", "start"]`)
	}
	return first + "\nFROM " + last, nil
}
