package deployservice

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

func TestReadDigest(t *testing.T) {
	dir := t.TempDir()
	valid := "sha256:" + strings.Repeat("a", 64)

	tests := []struct {
		name    string
		path    string
		want    string
		wantErr error
	}{
		{
			name: "valid digest with trailing newline",
			path: writeDigest(t, dir, "valid.txt", valid+"\n"),
			want: valid,
		},
		{
			name:    "missing file",
			path:    filepath.Join(dir, "missing.txt"),
			wantErr: domain.ErrInvalidDigestPath,
		},
		{
			name:    "directory is not a digest file",
			path:    dir,
			wantErr: domain.ErrInvalidDigestPath,
		},
		{
			name:    "oversized digest file is rejected",
			path:    writeDigest(t, dir, "oversized.txt", valid+strings.Repeat(" ", 4096)),
			wantErr: domain.ErrInvalidDigest,
		},
		{
			name:    "plain text is not a digest",
			path:    writeDigest(t, dir, "plain.txt", "not-a-sha256-digest"),
			wantErr: domain.ErrInvalidDigest,
		},
		{
			name:    "empty file is not a digest",
			path:    writeDigest(t, dir, "empty.txt", "   \n"),
			wantErr: domain.ErrInvalidDigest,
		},
		{
			name:    "short hash is not a digest",
			path:    writeDigest(t, dir, "short.txt", "sha256:"+strings.Repeat("a", 63)),
			wantErr: domain.ErrInvalidDigest,
		},
		{
			name:    "uppercase hash is not a digest",
			path:    writeDigest(t, dir, "uppercase.txt", "sha256:"+strings.Repeat("A", 64)),
			wantErr: domain.ErrInvalidDigest,
		},
		{
			name:    "wrong algorithm is not a digest",
			path:    writeDigest(t, dir, "algorithm.txt", "sha512:"+strings.Repeat("a", 64)),
			wantErr: domain.ErrInvalidDigest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReadDigest(tt.path)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("ReadDigest() error = %v, want error matching %v", err, tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.path) {
					t.Errorf("ReadDigest() error = %v, want it to name %s", err, tt.path)
				}
				if got != "" {
					t.Errorf("ReadDigest() = %q, want empty string on error", got)
				}
				return
			}

			if err != nil {
				t.Fatalf("ReadDigest() error = %v, want nil", err)
			}
			if got != tt.want {
				t.Fatalf("ReadDigest() = %q, want %q", got, tt.want)
			}
		})
	}
}

func writeDigest(t *testing.T, dir, name, content string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}
