package deployments

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const nxServe = "nx serve"
const nxEsbuild = "@nx/esbuild:esbuild"

type nxOptions struct {
	Platform, OutputPath, Main string
	Format                     []string
	EsbuildOptions             struct {
		EntryNames   string
		OutExtension map[string]string
	}
}

func (o nxOptions) entry(root string) string {
	if o.Platform != "node" || len(o.Format) != 1 || o.Format[0] != "cjs" || o.Main != root+"/main.ts" || o.EsbuildOptions.EntryNames != "" {
		return ""
	}
	if ext := o.EsbuildOptions.OutExtension[".js"]; ext != "" && ext != ".js" {
		return ""
	}
	out := o.OutputPath
	if (out != outputDirDist && !strings.HasPrefix(out, "dist/")) || filepath.Clean(out) != out || !safeBuildPath.MatchString(out) {
		return ""
	}
	return out + "/main.js"
}

func nxEntry(r io.Reader) string {
	var project struct {
		ProjectType, SourceRoot string
		Targets                 map[string]struct {
			Executor, DefaultConfiguration string
			Options                        nxOptions
			Configurations                 map[string]json.RawMessage
		}
	}
	if json.NewDecoder(io.LimitReader(r, buildOptionsMaxBytes)).Decode(&project) != nil {
		return ""
	}
	b := project.Targets["build"]
	if project.ProjectType != "application" || project.Targets["serve"].Executor != "@nx/js:node" || b.Executor != nxEsbuild {
		return ""
	}
	if override, ok := b.Configurations[b.DefaultConfiguration]; ok && json.Unmarshal(override, &b.Options) != nil {
		return ""
	}
	return b.Options.entry(project.SourceRoot)
}

// nx serve is a development target, commonly absent from production node_modules.
// Only replace that exact script when the root project's compiled Node target is unambiguous.
func nxRuntime(app string, p *packageJSON, recipe string) string {
	if p.Scripts["start"] != nxServe || p.Scripts["build"] != "nx build" || !hasDep(p, "nx") {
		return recipe
	}
	options, err := readBuildOptions(app)
	if err != nil || len(options.RuntimeCommand) != 0 {
		return recipe
	}
	path := filepath.Join(app, "project.json")
	if err := requireContainedPath(app, path); err != nil {
		return recipe
	}
	//nolint:gosec // Fixed, contained project.json beneath the validated app directory.
	f, err := os.Open(path)
	if err != nil {
		return recipe
	}
	defer func() { _ = f.Close() }()
	entry := nxEntry(f)
	if entry == "" {
		return recipe
	}
	cmd, _ := json.Marshal([]string{"node", entry})
	recipe = strings.Replace(recipe, "RUN npm run build\n", "RUN npm run build\nRUN test -f "+entry+"\n", 1)
	return strings.Replace(recipe, `CMD ["npm", "start"]`, "CMD "+string(cmd), 1)
}
