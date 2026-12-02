package routing

import (
	"errors"
	"strings"
	"testing"
)

func TestHostlessShadowingFailsClosed(t *testing.T) {
	for _, priority := range []int{100, 200} {
		if err := checkHostlessPrecedence([]Rule{{Priority: 1}}, priority); !errors.Is(err, ErrHostConflict) {
			t.Fatal(err)
		}
	}
	if err := checkHostlessPrecedence([]Rule{{Priority: 200}}, 100); err != nil {
		t.Fatal(err)
	}
}
func TestALBHostContractAndSharedNamespace(t *testing.T) {
	for _, host := range []string{"my-app." + strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + ".com", "my-app.apps.example.123"} {
		if err := ValidateHostname(host); err != nil {
			t.Fatal("test must be DNS-valid", err)
		}
		if err := ValidateALBHostname(host); err == nil {
			t.Fatal("accepted invalid ALB host")
		}
	}
	if err := ValidateALBHostname("my-app.apps.example.com"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"1-sandbox", "sandbox--v1", "sandbox.v1", "sandbox_1", "sandbox-"} {
		if ValidNamespace(name) {
			t.Fatal("accepted", name)
		}
	}
	for _, name := range []string{"a", "sandbox", "aws-pipeline-sandbox"} {
		if !ValidNamespace(name) {
			t.Fatal("rejected", name)
		}
	}
}
