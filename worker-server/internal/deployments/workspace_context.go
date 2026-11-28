package deployments

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Buildah normally reads only the context root's ignore file. Keep app-level
// exclusions when widening the context; never let a child undo a root exclusion.
func workspaceIgnore(root, app string) (string, error) {
	rel, err := filepath.Rel(root, app)
	if err != nil {
		return "", err
	}
	var rules strings.Builder
	if err := appendWorkspaceIgnores(root, app, rel, &rules); err != nil {
		return "", err
	}
	if err := excludeUnresolvedLinks(root, &rules); err != nil {
		return "", err
	}
	rules.WriteString(".git\n**/.git\n**/node_modules\n")
	return rules.String(), nil
}

func appendWorkspaceIgnores(root, app, rel string, rules *strings.Builder) error {
	dirs := []string{root}
	if root != app {
		dirs = append(dirs, app)
	}
	for _, dir := range dirs {
		for _, name := range []string{".containerignore", ".dockerignore"} {
			p := filepath.Join(dir, name)
			if _, err := os.Lstat(p); os.IsNotExist(err) {
				continue
			}
			if err := requireContainedPath(dir, p); err != nil {
				return err
			}
			data, err := os.ReadFile(p) //nolint:gosec // Fixed ignore filename and contained path.
			if err != nil {
				return err
			}
			if dir == root {
				rules.Write(data)
				rules.WriteByte('\n')
			} else {
				for _, s := range strings.Split(string(data), "\n") {
					s = strings.TrimSpace(s)
					if s == "" || strings.HasPrefix(s, "#") {
						continue
					}
					if strings.HasPrefix(s, "!") {
						return errors.New("nested ignore re-inclusions require an explicit workspace-root ignore file")
					}
					s = filepath.Clean(strings.Trim(s, "/"))
					if s == ".." || strings.HasPrefix(s, "../") {
						return errors.New("invalid nested ignore pattern")
					}
					fmt.Fprintf(rules, "%s/%s\n", rel, s)
				}
			}
			break
		}
	}
	return nil
}

func excludeUnresolvedLinks(root string, rules *strings.Builder) error {
	return filepath.WalkDir(root, func(p string, e fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if e.IsDir() && e.Name() == ".git" {
			return filepath.SkipDir
		}
		if e.Type()&os.ModeSymlink == 0 {
			return nil
		}
		err := requireContainedPath(root, p)
		if !os.IsNotExist(err) {
			return err
		}
		// A dangling link cannot be validated. Exclude it instead of following it during COPY.
		r, err := filepath.Rel(root, p)
		if err != nil || !safeBuildPath.MatchString(r) {
			return fmt.Errorf("cannot safely exclude dangling link %s", p)
		}
		fmt.Fprintln(rules, r)
		return nil
	})
}
