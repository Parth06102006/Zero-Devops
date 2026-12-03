package httpcheck

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func checker(t *testing.T, client *http.Client) *Checker {
	t.Helper()
	c, err := New(client, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/version" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Cache-Control") != "no-cache, no-store" || r.Header.Get("Pragma") != "no-cache" {
			t.Errorf("missing cache controls: %v", r.Header)
		}
		_, _ = fmt.Fprintln(w, "42")
	}))
	defer server.Close()
	got, err := checker(t, server.Client()).Version(context.Background(), server.URL+"/")
	if err != nil || got != "42" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestRejectsInvalidBaseWithoutRequest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	c := checker(t, server.Client())
	for _, base := range []string{"", "file:///etc/passwd", "http://", "http://user@localhost", server.URL + "/other", server.URL + "?x=1", server.URL + "?", server.URL + "#frag", "http://%zz"} {
		if _, err := c.Version(context.Background(), base); err == nil {
			t.Fatalf("accepted %q", base)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid base made %d requests", calls.Load())
	}
}

func TestRejectsMalformedAndOversizedResponses(t *testing.T) {
	for _, body := range []string{"", "0", "-1", "+1", "01", "1\n2", "garbage", `{\"version\":1}`, strings.Repeat("9", maxVersionBytes+1)} {
		t.Run(fmt.Sprintf("len=%d-%q", len(body), body[:min(len(body), 12)]), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }))
			defer server.Close()
			if _, err := checker(t, server.Client()).Version(context.Background(), server.URL); err == nil {
				t.Fatalf("accepted %q", body[:min(len(body), 12)])
			}
		})
	}
}

func TestRejectsHTTPErrorAndDoesNotFollowRedirects(t *testing.T) {
	var followed atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { followed.Add(1); _, _ = fmt.Fprint(w, "1") }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, http.StatusFound) }))
	defer redirect.Close()
	original := redirect.Client()
	c := checker(t, original)
	if _, err := c.Version(context.Background(), redirect.URL); err == nil {
		t.Fatal("accepted redirect")
	}
	if followed.Load() != 0 {
		t.Fatal("followed redirect to another host")
	}
	if original.CheckRedirect != nil || original.Timeout != 0 {
		t.Fatal("mutated caller's HTTP client")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "bad", http.StatusServiceUnavailable) }))
	defer server.Close()
	if _, err := checker(t, server.Client()).Version(context.Background(), server.URL); err == nil {
		t.Fatal("accepted HTTP 503")
	}
}

func TestStaticVersionDocument(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"version":42}`, true}, {`null`, false}, {`{"version":0}`, false},
		{`{"version":"42"}`, false}, {`{"version":42,"extra":1}`, false}, {`{"version":42} {}`, false},
		{`{"version":42,"version":null}`, false}, {`{"Version":42}`, false}, {`{"version":null}`, false},
		{`{"version":9007199254740992}`, false}, {`{"version":9007199254740993}`, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/version.json" {
				t.Errorf("wrong static version path %s", r.URL.Path)
			}
			_, _ = fmt.Fprint(w, tc.body)
		}))
		c, err := NewStatic(server.Client(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		version, err := c.Version(context.Background(), server.URL)
		server.Close()
		if tc.valid && (err != nil || version != "42") {
			t.Fatalf("valid static doc: %q %v", version, err)
		}
		if !tc.valid && err == nil {
			t.Fatalf("accepted static doc %s", tc.body)
		}
	}
}

func TestTimeoutAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(250 * time.Millisecond):
		}
	}))
	defer server.Close()
	c, err := New(server.Client(), 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Version(context.Background(), server.URL); err == nil {
		t.Fatal("expected timeout")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Version(ctx, server.URL); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if _, err := New(nil, 0); err == nil {
		t.Fatal("accepted zero timeout")
	}
}
