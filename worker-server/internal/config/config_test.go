package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
)

func TestLoadConfigReadsDotEnvFile(t *testing.T) {
	originalDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(originalDir); err != nil {
			t.Fatal(err)
		}
	}()

	viper.Reset()
	defer viper.Reset()

	tempDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tempDir, ".env"), []byte("DATABASE_HOST=localhost\nAWS_ARTIFACT_BUCKET=test-bucket\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tempDir); err != nil {
		t.Fatal(err)
	}

	LoadConfig()

	if got := viper.GetString("DATABASE_HOST"); got != "localhost" {
		t.Fatalf("DATABASE_HOST = %q, want %q", got, "localhost")
	}
	if got := viper.GetString("AWS_ARTIFACT_BUCKET"); got != "test-bucket" {
		t.Fatalf("AWS_ARTIFACT_BUCKET = %q, want %q", got, "test-bucket")
	}
}

func TestLoadConfigDoesNotPanicWhenDotEnvMissing(t *testing.T) {
	originalDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(originalDir); err != nil {
			t.Fatal(err)
		}
	}()

	viper.Reset()
	defer viper.Reset()

	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("LoadConfig panicked for missing .env: %v", r)
		}
	}()

	LoadConfig()
}
