package versiondoc

import (
	"strconv"
	"testing"
)

func TestStrictBrowserVersionContract(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `{"version":42,"version":null}`, `{"version":42,"version":42}`, `{"Version":42}`, `{"version":null}`, `{"version":42.0}`, `{"version":4.2e1}`, `{"version":0}`, `{"version":42,"other":0}`, `{"version":42} {}`} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
	if n, err := Parse([]byte(" \n{\"version\":42}\n")); err != nil || n != 42 {
		t.Fatalf("valid: %d %v", n, err)
	}
}

func TestBrowserSafeIntegerBoundary(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("safe-integer boundary exceeds native int range")
	}
	if n, err := Parse([]byte(`{"version":9007199254740991}`)); err != nil || int64(n) != MaxVersion {
		t.Fatalf("maximum safe version: %d %v", n, err)
	}
	for _, body := range []string{`{"version":9007199254740992}`, `{"version":9007199254740993}`, `{"version":9223372036854775807}`} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Fatalf("accepted unsafe browser version: %s", body)
		}
	}
}
