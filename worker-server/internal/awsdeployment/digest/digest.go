// Package digest validates the immutable image identity accepted by the
// deployment API. It deliberately contains only standard-library helpers so it
// can be used by request validation, local compatibility parsing, and routing
// code without importing an AWS SDK.
package digest

import (
	"fmt"
	"regexp"
	"strings"
)

var digestRe = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// Validate reports whether s is exactly "sha256:" followed by 64 lowercase
// hexadecimal characters. It does not trim whitespace: a value with surrounding
// space is malformed and must be rejected rather than silently normalized.
func Validate(s string) error {
	if !digestRe.MatchString(s) {
		return fmt.Errorf("must be sha256:<64 lowercase hex>")
	}
	return nil
}

// Normalize trims surrounding whitespace from a local digest-file value and
// then validates it. This compatibility helper is only for local testing; a
// request body digest must use Validate directly.
func Normalize(s string) (string, error) {
	d := strings.TrimSpace(s)
	if err := Validate(d); err != nil {
		return "", err
	}
	return d, nil
}
