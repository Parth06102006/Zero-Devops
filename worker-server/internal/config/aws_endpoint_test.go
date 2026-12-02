package config

import "testing"

func TestValidateEmulatorEndpoint(t *testing.T) {
	for _, endpoint := range []string{"", "http://localhost:4566", "http://127.0.0.1:4566", "http://[::1]:4566", "http://localstack:4566"} {
		if err := ValidateEmulatorEndpoint(endpoint); err != nil {
			t.Errorf("ValidateEmulatorEndpoint(%q) = %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{"https://aws.example", "http://evil.localstack:4566", "http://192.0.2.10:4566", "file:///tmp", "http://user:pass@localhost:4566", "http://localhost:4566/path", "http://localhost:4566?redirect=1"} {
		if err := ValidateEmulatorEndpoint(endpoint); err == nil {
			t.Errorf("ValidateEmulatorEndpoint(%q) accepted non-emulator endpoint", endpoint)
		}
	}
}
