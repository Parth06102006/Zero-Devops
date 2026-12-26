package deployments

import (
	"testing"

	"Zero_Devops/worker_server/internal/domain"
)

func TestBuildArtifactTypeKeepsStaticRecipesSeparateFromDockerfiles(t *testing.T) {
	cases := []struct {
		name       string
		builder    *Builder
		dockerfile bool
		want       domain.BuildArtifactType
	}{
		{"static recipe", &Builder{Name: "vite", DefaultOutputDir: "dist"}, false, domain.BuildArtifactStatic},
		{"plain HTML", htmlBuilder, false, domain.BuildArtifactStatic},
		{"explicit Dockerfile is a container", &Builder{Name: builderDocker}, true, domain.BuildArtifactDynamic},
		{"server recipe", &Builder{Name: "nextjs"}, false, domain.BuildArtifactDynamic},
		{"Dockerfile overrides inferred static output", &Builder{Name: "vite", DefaultOutputDir: "dist"}, true, domain.BuildArtifactDynamic},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := buildArtifactType(tc.builder, tc.dockerfile); got != tc.want {
				t.Fatalf("buildArtifactType() = %q, want %q", got, tc.want)
			}
		})
	}
}
