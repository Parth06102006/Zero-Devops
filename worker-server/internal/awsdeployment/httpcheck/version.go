// Package httpcheck verifies the version exposed by a dynamic application.
package httpcheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/versiondoc"
)

const maxVersionBytes = 4096

// Checker fetches /version from an app's trusted base endpoint. It is not wired
// into the executable until the real service adapter supplies that endpoint.
type Checker struct {
	client *http.Client
	static bool
}

// New creates a checker with a required positive timeout. A supplied client is
// copied, so its transport can be injected without changing the caller's
// redirect policy or timeout. Redirects are never followed: the service's
// response must come from the intended host rather than a redirected endpoint.
func New(client *http.Client, timeout time.Duration) (*Checker, error) {
	if timeout <= 0 {
		return nil, errors.New("httpcheck: timeout must be positive")
	}
	var c http.Client
	if client != nil {
		c = *client
	}
	c.Timeout = timeout
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Checker{client: &c}, nil
}

// NewStatic creates a checker for a site's {"version":N} /version.json.
func NewStatic(client *http.Client, timeout time.Duration) (*Checker, error) {
	c, err := New(client, timeout)
	if err != nil {
		return nil, err
	}
	c.static = true
	return c, nil
}

// Version returns the positive decimal build number served as plain text by
// GET /version (or the numeric version.json field for NewStatic). Only HTTP(S)
// base URLs without credentials, path, query or
// fragment are accepted. Non-200 responses, redirects, oversized responses and
// malformed versions fail closed and cause the orchestrator to roll back.
func (c *Checker) Version(ctx context.Context, base string) (string, error) {
	u, err := parseServiceURL(base)
	if err != nil {
		return "", err
	}
	u.Path = "/version"
	if c.static {
		u.Path = "/version.json"
	}
	u.RawPath = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return "", fmt.Errorf("httpcheck: create version request: %w", err)
	}
	req.Header.Set("Cache-Control", "no-cache, no-store")
	req.Header.Set("Pragma", "no-cache")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("httpcheck: fetch version: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("httpcheck: unexpected version response status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxVersionBytes+1))
	if err != nil {
		return "", fmt.Errorf("httpcheck: read version: %w", err)
	}
	if len(body) > maxVersionBytes {
		return "", errors.New("httpcheck: version response too large")
	}
	if c.static {
		version, err := versiondoc.Parse(body)
		if err != nil {
			return "", fmt.Errorf("httpcheck: invalid version.json: %w", err)
		}
		return strconv.Itoa(version), nil
	}
	version := strings.TrimSpace(string(body))
	n, err := strconv.Atoi(version)
	if err != nil || n < 1 || strconv.Itoa(n) != version {
		return "", errors.New("httpcheck: version must be a positive decimal build number")
	}
	return version, nil
}

func parseServiceURL(base string) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" || u.User != nil || (u.Path != "" &&
		u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("httpcheck: invalid service base URL")
	}
	return u, nil
}

var _ domain.VersionChecker = (*Checker)(nil)
