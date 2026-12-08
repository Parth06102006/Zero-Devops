package deployments

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const pythonEntrypointScanBytes = 64 << 10

var flaskApplication = regexp.MustCompile(`(?m)^app[\t ]*=[\t ]*(?:flask\.)?Flask\(`)

// Infer only the conventional pip Flask WSGI entrypoint. Never replace a project's
// command or modify a locked Python environment to add a server.
func flaskRuntime(app, pm, content string, opts buildOptions) string {
	if pm != pkgManagerPip || len(opts.RuntimeCommand) != 0 || hasConfigFile(app, "main.py") {
		return content
	}
	path := filepath.Join(app, "app.py")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return content
	}
	//nolint:gosec // Fixed app-relative name, regular file in the validated checkout; bound reads of third-party source.
	f, err := os.Open(path)
	if err != nil {
		return content
	}
	defer func() { _ = f.Close() }()
	src, err := io.ReadAll(io.LimitReader(f, pythonEntrypointScanBytes))
	if err != nil || !flaskApplication.Match(src) {
		return content
	}
	// Use the same pip transaction so requirements/constraints still govern the Gunicorn version.
	content = strings.Replace(content, "pip install --no-cache-dir -r requirements.txt", "pip install --no-cache-dir -r requirements.txt gunicorn", 1)
	return strings.Replace(content, `CMD ["python", "main.py"]`, `CMD ["gunicorn", "--bind", "0.0.0.0:8000", "app:app"]`, 1)
}
