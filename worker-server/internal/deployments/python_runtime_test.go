package deployments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFlaskAppWithoutMainUsesWSGIServer(t *testing.T) {
	for _, tc := range []struct {
		name, src, extra, want string
		infer                  bool
	}{
		{"conventional WSGI", "from flask import Flask\napp = Flask(__name__)\n", "", "app:app", true},
		{"existing main wins", "app = Flask(__name__)\n", "main.py", "main.py", false},
		{"unrelated app module", "app = object()\n", "", "main.py", false},
		{"explicit command wins", "app = Flask(__name__)\n", "zero-devops.build.json", "custom.py", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := t.TempDir()
			writeFile(t, app, "requirements.txt", "Flask\n")
			writeFile(t, app, "app.py", tc.src)
			if tc.extra != "" {
				writeFile(t, app, tc.extra, `{"runtime_command":["python","custom.py"]}`)
			}
			if err := writeAppDockerfile(app, app, pythonBuilder, detectPythonPackageManager(app)); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(app, "Dockerfile"))
			if err != nil {
				t.Fatal(err)
			}
			_, cmd, _ := strings.Cut(string(data), "\nCMD ")
			if !strings.Contains(cmd, tc.want) || strings.Contains(cmd, "gunicorn") != tc.infer {
				t.Fatalf("unexpected image command: %s", cmd)
			}
			if strings.Contains(string(data), "-r requirements.txt gunicorn") != tc.infer {
				t.Fatalf("unexpected WSGI server installation: %s", data)
			}
		})
	}
}
