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

// Entry point for the queue-free campaign. All source paths are inside a disposable builder.
func TestCampaignFifty(t *testing.T) {
 const root="/tmp/src"
 job:=domain.DeployJob{WorkingDir:os.Getenv("APP_DIR"),DeploymentID:"zd50"}; log:=zap.NewNop()
 r:=map[string]any{"stage":"prepare"};save:=func(){b,e:=json.Marshal(r);if e!=nil{t.Fatal(e)};if e=os.WriteFile("/tmp/zd50-result.json",b,0600);e!=nil{t.Fatal(e)}};save();fail:=func(e error){r["error"]=e.Error();save();t.Fatal(e)}
 a,e:=ResolveAppDir(root,job.WorkingDir);if e!=nil{fail(e)};if e=requireContainedPath(root,a);e!=nil{fail(e)};if e=validateContextPaths(root,a);e!=nil{fail(e)};b,pm,c,e:=prepareApp(root,a,job,log);if e!=nil{fail(e)};r["framework"]=b.Name;r["manager"]=pm;r["context"]=c;r["stage"]="image-build";save()
 now:=time.Now();ctx,cancel:=context.WithTimeout(context.Background(),15*time.Minute);defer cancel();p,out,e:=buildAndSaveImage(ctx,job,a,c,"localhost/zd50:case",nodeRecipe(b),log);if e!=nil && strings.Contains(out,ssrMismatchSentinel){r["ssr_retry"]=true;p,e=retryAsDynamic(ctx,a,c,pm,job,"localhost/zd50:case",log)};r["build_export_seconds"]=time.Since(now).Seconds();if e!=nil{fail(e)};s,e:=os.Stat(p);if e!=nil{fail(e)};r["archive_bytes"]=s.Size();r["stage"]="built";save()
}
