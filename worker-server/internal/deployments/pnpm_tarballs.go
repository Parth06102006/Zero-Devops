package deployments

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func renderPNPMTarballs(app, content string) (string, error) {
	pkg, err := readPackageJSON(app)
	if err != nil {
		return "", err
	}
	paths := map[string]bool{}
	if err := addPNPMTarballs(app, paths, pkg.Dependencies, pkg.OptionalDependencies); err != nil {
		return "", err
	}
	content = copyPNPMTarballs(content, pmProductionInstallCommands[pkgManagerPNPM], paths)
	if err := addPNPMTarballs(app, paths, pkg.DevDependencies); err != nil {
		return "", err
	}
	return copyPNPMTarballs(content, pmInstallCommands[pkgManagerPNPM], paths), nil
}

func addPNPMTarballs(app string, paths map[string]bool, groups ...map[string]string) error {
	for _, deps := range groups {
		for _, spec := range deps {
			path, local := strings.CutPrefix(spec, "file:")
			if !local || (!strings.HasSuffix(path, ".tgz") && !strings.HasSuffix(path, ".tar.gz")) {
				continue
			}
			path = strings.TrimPrefix(path, "./")
			if paths[path] {
				continue
			}
			if err := validatePNPMTarball(app, path); err != nil {
				return err
			}
			paths[path] = true
		}
	}
	return nil
}

func copyPNPMTarballs(content, install string, paths map[string]bool) string {
	var copies strings.Builder
	// Exact COPYs let Buildah enforce the effective ignore rules; excluded archives fail here, before installation.
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		args, _ := json.Marshal([]string{path, "./" + path})
		fmt.Fprintf(&copies, "COPY %s\n", args)
	}
	step := "\nRUN " + install + "\n"
	return strings.ReplaceAll(content, step, "\n"+copies.String()+"RUN "+install+"\n")
}

func validatePNPMTarball(root, path string) error {
	if !safeBuildPath.MatchString(path) || !filepath.IsLocal(path) || filepath.Clean(path) != path || strings.HasPrefix(path, "-") {
		return fmt.Errorf("pnpm local tarball %q must be an exact relative build-context path", path)
	}
	parts := strings.Split(path, "/")
	for i, part := range parts {
		root = filepath.Join(root, part)
		info, err := os.Lstat(root)
		if err != nil {
			return fmt.Errorf("pnpm local tarball %q: %w", path, err)
		}
		if (i < len(parts)-1 && !info.IsDir()) || (i == len(parts)-1 && !info.Mode().IsRegular()) {
			return fmt.Errorf("pnpm local tarball %q must be a regular file with no symlink components", path)
		}
	}
	return nil
}
