package deployments

import (
	"errors"
	"go/build"
	"os"
	"path/filepath"
)

// Inspect package declarations and Linux build tags without running project code.
// Keep the root when it is executable; never guess between multiple binaries.
func defaultGoTarget(app string) (string, error) {
	ctx := build.Default
	ctx.GOOS = "linux"
	ctx.CgoEnabled = false
	isMain := func(dir string) bool { p, err := ctx.ImportDir(dir, 0); return err == nil && p.Name == "main" }
	if isMain(app) {
		return ".", nil
	}
	cmd := filepath.Join(app, "cmd")
	info, err := os.Lstat(cmd)
	if errors.Is(err, os.ErrNotExist) {
		return ".", nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return ".", nil
	}
	dirs, err := os.ReadDir(cmd)
	if err != nil {
		return "", err
	}
	target := "."
	for _, d := range dirs {
		path := filepath.Join(cmd, d.Name())
		if !d.IsDir() || hasConfigFile(path, "go.mod") || !isMain(path) {
			continue
		}
		if target != "." {
			return "", errors.New("multiple Go commands: select go_package in zero-devops.build.json")
		}
		target = filepath.Join("cmd", d.Name())
	}
	return target, nil
}
