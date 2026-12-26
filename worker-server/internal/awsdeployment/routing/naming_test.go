package routing

import (
	"errors"
	"strings"
	"testing"
)

func TestHostname(t *testing.T) {
	host, err := Hostname("my-app", "apps.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if host != "my-app.apps.example.com" {
		t.Fatalf("host = %q", host)
	}
	if err := ValidateHostname(host); err != nil {
		t.Fatalf("derived host is not a valid hostname: %v", err)
	}

	again, err := Hostname("my-app", "apps.example.com")
	if err != nil || again != host {
		t.Fatalf("hostname is not deterministic: %q, %v", again, err)
	}
}

func TestHostnameRejectsBadNamespaceAndProject(t *testing.T) {
	badNamespaces := []string{
		"", "localhost", "Example.com", "example.com.", "exa mple.com",
		"https://example.com", "example.com/path", "example.com:443",
		"*.example.com", "example..com", "-example.com", "example-.com",
	}
	for _, ns := range badNamespaces {
		if _, err := Hostname("my-app", ns); !errors.Is(err, ErrInvalidHostNamespace) {
			t.Errorf("Hostname(namespace=%q) error = %v, want ErrInvalidHostNamespace", ns, err)
		}
	}
	for _, project := range []string{
		"", "a", "MyApp", "-app", "app-", "app--", "app_1", strings.Repeat("a", 40),
	} {
		if _, err := Hostname(project, "example.com"); !errors.Is(err, ErrInvalidProject) {
			t.Errorf("Hostname(project=%q) error = %v, want ErrInvalidProject", project, err)
		}
	}
	// Trailing hyphens are rejected by the shared project validator, so
	// validation and hostname derivation agree instead of failing later.
	if _, err := Hostname("app-", "example.com"); !errors.Is(err, ErrInvalidProject) {
		t.Errorf("Hostname(project=app-) error = %v, want ErrInvalidProject", err)
	}
}

func TestHostnameRejectsOverlongResult(t *testing.T) {
	base := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 58)
	if err := ValidateHostNamespace(base); err != nil {
		t.Fatalf("test base should be legal: %v", err)
	}
	// Project adds a label plus a dot, pushing the result past 253.
	if _, err := Hostname(strings.Repeat("p", 39), base); !errors.Is(err, ErrInvalidHostname) {
		t.Fatalf("Hostname() error = %v, want ErrInvalidHostname", err)
	}
}

func TestVerifyHostnameFailsClosedOnForeignHost(t *testing.T) {
	if err := VerifyHostname("my-app", "example.com", "my-app.example.com"); err != nil {
		t.Fatalf("owned host rejected: %v", err)
	}
	if err := VerifyHostname("my-app", "example.com", "other-app.example.com"); !errors.Is(err, ErrHostConflict) {
		t.Fatalf("foreign host error = %v, want ErrHostConflict", err)
	}
}

func TestTargetGroupName(t *testing.T) {
	name, err := TargetGroupName("sbx", "my-app")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, "tg-sbx-my-app-") {
		t.Fatalf("name = %q, want readable prefix and project", name)
	}
	if len(name) > MaxTargetGroupNameLength {
		t.Fatalf("name %q is %d chars, limit %d", name, len(name), MaxTargetGroupNameLength)
	}
	again, err := TargetGroupName("sbx", "my-app")
	if err != nil || again != name {
		t.Fatalf("name is not deterministic: %q, %v", again, err)
	}
}

func TestTargetGroupNameLengthAndDistinctness(t *testing.T) {
	longA := strings.Repeat("a", 39)
	longB := strings.Repeat("a", 38) + "b"
	nameA, err := TargetGroupName("prod", longA)
	if err != nil {
		t.Fatal(err)
	}
	nameB, err := TargetGroupName("prod", longB)
	if err != nil {
		t.Fatal(err)
	}
	if len(nameA) > MaxTargetGroupNameLength || len(nameB) > MaxTargetGroupNameLength {
		t.Fatalf("names exceed limit: %d, %d", len(nameA), len(nameB))
	}
	if strings.HasSuffix(nameA, "-") || strings.Contains(nameA, "--") {
		t.Fatalf("truncation left an invalid name: %q", nameA)
	}
	if nameA == nameB {
		t.Fatalf("distinct long projects collided: %q", nameA)
	}

	// Determinism and the 64-bit suffix across legal project boundaries.
	for _, project := range []string{"ab", longA} {
		first, err := TargetGroupName("prod", project)
		if err != nil {
			t.Fatal(err)
		}
		again, err := TargetGroupName("prod", project)
		if err != nil || again != first {
			t.Fatalf("TargetGroupName(%q) is not deterministic: %q, %v", project, again, err)
		}
		suffix := first[strings.LastIndex(first, "-")+1:]
		if len(suffix) != 16 {
			t.Fatalf("hash suffix %q is %d chars, want 16 (64 bits)", suffix, len(suffix))
		}
		if len(first) > MaxTargetGroupNameLength {
			t.Fatalf("name %q exceeds %d characters", first, MaxTargetGroupNameLength)
		}
	}
	// The maximum legal prefix still supports all legal project names, keeping
	// at least one readable project character and the complete 64-bit suffix.
	maxPrefix, err := TargetGroupName("abcdefgh", strings.Repeat("a", 39))
	if err != nil || len(maxPrefix) > MaxTargetGroupNameLength {
		t.Fatalf("maximum prefix name = %q, %v", maxPrefix, err)
	}
	if !strings.HasPrefix(maxPrefix, "tg-abcdefgh-aaa-") || strings.Contains(maxPrefix, "--") {
		t.Fatalf("maximum prefix truncation = %q", maxPrefix)
	}
}

// Regression for the observed 32-bit truncation collision: these two legal
// projects previously derived the same 8-hex suffix. No finite hash proves
// uniqueness, but the 64-bit suffix must at least keep this known pair apart.
func TestTargetGroupNameKnown32BitCollisionRegression(t *testing.T) {
	const projectA = "aaaaaaaaaaaaaaac56a"
	const projectB = "aaaaaaaaaaaaaaa1f99a"
	nameA, err := TargetGroupName("prod", projectA)
	if err != nil {
		t.Fatal(err)
	}
	nameB, err := TargetGroupName("prod", projectB)
	if err != nil {
		t.Fatal(err)
	}
	if nameA == nameB {
		t.Fatalf("known collision persists: both projects derive %q", nameA)
	}
	if err := VerifyTargetGroupOwnership("prod", projectA, TargetGroupIdentity{Name: nameA, ProjectTag: projectA}); err != nil {
		t.Fatalf("owned target group rejected: %v", err)
	}
	if err := VerifyTargetGroupOwnership("prod", projectB, TargetGroupIdentity{Name: nameA, ProjectTag: projectB}); !errors.Is(err, ErrTargetGroupConflict) {
		t.Fatalf("foreign name accepted: %v", err)
	}
}

func TestTargetGroupNameRejectsBadInput(t *testing.T) {
	for _, prefix := range []string{"", "-sbx", "sbx-", "SBX", "a-very-long-prefix"} {
		if _, err := TargetGroupName(prefix, "my-app"); !errors.Is(err, ErrInvalidProject) {
			t.Errorf("prefix %q error = %v, want ErrInvalidProject", prefix, err)
		}
	}
	if _, err := TargetGroupName("sbx", "MyApp"); !errors.Is(err, ErrInvalidProject) {
		t.Errorf("bad project error = %v, want ErrInvalidProject", err)
	}
}

func TestTargetGroupOwnership(t *testing.T) {
	name, err := TargetGroupName("sbx", "my-app")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyTargetGroupOwnership("sbx", "my-app", TargetGroupIdentity{Name: name, ProjectTag: "my-app"}); err != nil {
		t.Fatalf("owned target group rejected: %v", err)
	}
	otherName, err := TargetGroupName("sbx", "other-app")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		existing TargetGroupIdentity
	}{
		{name: "foreign name", existing: TargetGroupIdentity{Name: otherName, ProjectTag: "my-app"}},
		{name: "foreign tag", existing: TargetGroupIdentity{Name: name, ProjectTag: "other-app"}},
		{name: "missing tag", existing: TargetGroupIdentity{Name: name, ProjectTag: ""}},
	} {
		if err := VerifyTargetGroupOwnership("sbx", "my-app", tc.existing); !errors.Is(err, ErrTargetGroupConflict) {
			t.Errorf("%s error = %v, want ErrTargetGroupConflict", tc.name, err)
		}
	}
	if err := verifyProjectTag("my-app", "my-app"); err != nil {
		t.Fatalf("owned tag rejected: %v", err)
	}
	for _, tag := range []string{"", "other-app"} {
		if err := verifyProjectTag("my-app", tag); !errors.Is(err, ErrTargetGroupConflict) {
			t.Errorf("owner tag %q error = %v, want ErrTargetGroupConflict", tag, err)
		}
	}
}
