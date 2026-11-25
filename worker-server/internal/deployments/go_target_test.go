package deployments

import (
	"strings"
	"testing"
)

func TestDefaultGoCommandPackage(t *testing.T) {
	for _, tc := range []struct {
		name      string
		paths     []string
		want      string
		ambiguous bool
	}{
		{"single command", []string{"cmd/service/main.go"}, "./cmd/service", false},
		{"root wins", []string{"main.go", "cmd/tool/main.go"}, ".", false},
		{"several commands", []string{"cmd/a/main.go", "cmd/b/main.go"}, "", true},
		{"nested module not a command", []string{"cmd/other/main.go", "cmd/other/go.mod", "cmd/service/main.go"}, "./cmd/service", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "go.mod", "module example.org/app\ngo 1.25\n")
			for _, p := range tc.paths {
				writeFile(t, dir, p, "package main\nfunc main(){}\n")
			}
			out, err := renderGoBuild(dir, "__GO_BUILD__")
			if tc.ambiguous {
				if err == nil || !strings.Contains(err.Error(), "go_package") {
					t.Fatalf("wanted actionable ambiguous go_package, got %s %v", out, err)
				}
				return
			}
			if err != nil || !strings.HasSuffix(out, `"`+tc.want+`"]`) {
				t.Fatalf("wanted %q, got %s %v", tc.want, out, err)
			}
		})
	}
}
