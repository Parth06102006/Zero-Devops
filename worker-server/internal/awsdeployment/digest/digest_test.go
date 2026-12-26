package digest

import (
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	valid := "sha256:" + strings.Repeat("a", 64)
	if err := Validate(valid); err != nil {
		t.Fatalf("valid digest rejected: %v", err)
	}
	for _, value := range []string{
		"",
		"sha256:",
		"sha256:" + strings.Repeat("a", 63),
		"sha256:" + strings.Repeat("a", 65),
		"sha256:" + strings.Repeat("A", 64),
		"sha512:" + strings.Repeat("a", 64),
		" " + valid,
		valid + " ",
		"not-a-digest",
	} {
		if err := Validate(value); err == nil {
			t.Errorf("Validate(%q) = nil, want error", value)
		}
	}
}

func TestNormalizeTrimsOnlyLocalFileWhitespace(t *testing.T) {
	valid := "sha256:" + strings.Repeat("b", 64)
	got, err := Normalize("  " + valid + "\n")
	if err != nil || got != valid {
		t.Fatalf("Normalize() = %q, %v", got, err)
	}
	if _, err := Normalize("  " + valid[:20] + " "); err == nil {
		t.Fatal("Normalize accepted a malformed digest")
	}
}
