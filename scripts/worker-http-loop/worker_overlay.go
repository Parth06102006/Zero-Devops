// Queue-free test adapter for the worker, mapped into internal/deployments at compile time.
package deployments

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/domain"
	"go.uber.org/zap"
)

func TestLoopMeasurement(t *testing.T) {
	const root = "/tmp/src"
	job := domain.DeployJob{WorkingDir: os.Getenv("APP_DIR"), DeploymentID: "loop"}
	tag := os.Getenv("IMAGE_TAG")
	if !strings.HasPrefix(tag, "localhost/zdloop-") {
		t.Fatal("missing campaign image tag")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	log := zap.NewNop()
	result := map[string]any{"stage": "prepare"}
	save := func() {
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("/tmp/case-result.json", data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(err error) {
		if err != nil {
			result["error"] = err.Error()
			save()
			t.Fatal(err)
		}
	}
	save()
	app, err := ResolveAppDir(root, job.WorkingDir)
	check(err)
	check(requireContainedPath(root, app))
	check(validateContextPaths(root, app))
	if b, e := detectFramework(app); e == nil {
		result["template"] = b.Template
		result["framework"] = b.Name
	}
	b, pm, owner, err := prepareApp(root, app, job, log)
	check(err)
	result["template"] = b.Template
	result["framework"] = b.Name
	result["manager"] = pm
	result["context"] = owner
	result["stage"] = "image-build"
	save()
	now := time.Now()
	archive, output, err := buildAndSaveImage(ctx, job, app, owner, tag, nodeRecipe(b), log)
	if err != nil && strings.Contains(output, ssrMismatchSentinel) {
		result["ssr_retry"] = true
		archive, err = retryAsDynamic(ctx, app, owner, pm, job, tag, log)
	}
	result["build_export_seconds"] = time.Since(now).Seconds()
	check(err)
	s, err := os.Stat(archive)
	check(err)
	result["archive_bytes"] = s.Size()
	result["archive"] = archive
	result["stage"] = "built"
	save()
}
