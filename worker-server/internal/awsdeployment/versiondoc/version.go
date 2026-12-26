// Package versiondoc defines the exact browser-visible static version contract.
package versiondoc

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// MaxVersion is the largest integer JSON.parse can represent exactly in a
// browser. Static build and admission checks share this bound.
const MaxVersion int64 = 1<<53 - 1

// Parse requires exactly one lowercase member with a positive canonical integer
// no greater than MaxVersion.
// Token parsing rejects duplicate members, case aliases, null and extra objects.
func Parse(body []byte) (int, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	invalid := errors.New("version.json must contain exactly one lowercase safe positive integer version")
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return 0, invalid
	}
	key, err := d.Token()
	if err != nil || key != "version" {
		return 0, invalid
	}
	value, err := d.Token()
	number, ok := value.(json.Number)
	if err != nil || !ok {
		return 0, invalid
	}
	n, err := strconv.Atoi(string(number))
	if err != nil || n < 1 || int64(n) > MaxVersion || strconv.Itoa(n) != string(number) || d.More() {
		return 0, invalid
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') {
		return 0, invalid
	}
	if _, err := d.Token(); err != io.EOF {
		return 0, invalid
	}
	return n, nil
}
