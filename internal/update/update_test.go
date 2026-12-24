package update

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"v1.8.8", "v1.8.9", -1, true},
		{"v1.8.8", "v1.9.0", -1, true},
		{"v1.8.8", "v2.0.0", -1, true},
		{"v1.8.8", "v1.8.8", 0, true},
		{"1.8.8", "v1.8.8", 0, true},
		{"v1.8.9", "v1.8.8", 1, true},
		{"v1.8", "v1.8.0", 0, true},
		{"v1.8.8-beta.1", "v1.8.8", -1, true},
		{"v1.8.8-beta.1", "v1.8.8-beta.2", -1, true},
		{"v1.8.8-alpha", "v1.8.8-beta", -1, true},
		{"v1.8.2.beta", "v1.8.2", -1, true},
		{"v1.8.2.beta", "v1.8.3", -1, true},
		{"v1.8.8+build1", "v1.8.8+build2", 0, true},
		{"dev", "v1.8.8", 0, false},
		{"", "v1.8.8", 0, false},
	}
	for _, tc := range cases {
		got, ok := CompareVersions(tc.a, tc.b)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("CompareVersions(%q,%q) = %d,%v want %d,%v", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}
}

func TestIsNewer(t *testing.T) {
	if !IsNewer("v1.8.8", "v1.8.9") {
		t.Fatalf("v1.8.9 should be newer than v1.8.8")
	}
	if IsNewer("v1.8.8", "v1.8.8") {
		t.Fatalf("same version should not be newer")
	}
	if IsNewer("v1.8.8", "v1.8.7") {
		t.Fatalf("older version should not be newer")
	}
	if IsNewer("dev", "v1.8.8") {
		t.Fatalf("invalid current version should not report newer")
	}
}

func TestFetchLatestSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("unexpected Accept header: %q", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.8.9","html_url":"https://github.com/liper/thinkbook-tools/releases/tag/v1.8.9","name":"v1.8.9","published_at":"2026-12-24T00:00:00Z"}`))
	}))
	defer srv.Close()

	rel, err := fetchLatest(context.Background(), srv.Client(), srv.URL, DefaultRepo)
	if err != nil {
		t.Fatalf("fetchLatest failed: %v", err)
	}
	if rel.Tag != "v1.8.9" || rel.URL == "" {
		t.Fatalf("unexpected release: %+v", rel)
	}
}

func TestFetchLatestFallbackURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v1.8.9"}`))
	}))
	defer srv.Close()

	rel, err := fetchLatest(context.Background(), srv.Client(), srv.URL, DefaultRepo)
	if err != nil {
		t.Fatalf("fetchLatest failed: %v", err)
	}
	if rel.URL != "https://github.com/liper/thinkbook-tools/releases/tag/v1.8.9" {
		t.Fatalf("unexpected fallback URL: %q", rel.URL)
	}
}

func TestFetchLatestNoRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	_, err := fetchLatest(context.Background(), srv.Client(), srv.URL, DefaultRepo)
	if !errors.Is(err, ErrNoRelease) {
		t.Fatalf("expected ErrNoRelease, got %v", err)
	}
}

func TestFetchLatestHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	_, err := fetchLatest(context.Background(), srv.Client(), srv.URL, DefaultRepo)
	if err == nil || errors.Is(err, ErrNoRelease) {
		t.Fatalf("expected HTTP error, got %v", err)
	}
}

func TestFetchLatestInvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{invalid`))
	}))
	defer srv.Close()

	_, err := fetchLatest(context.Background(), srv.Client(), srv.URL, DefaultRepo)
	if err == nil {
		t.Fatalf("expected JSON parse error")
	}
}

func TestFetchLatestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(`{"tag_name":"v1.8.9"}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := fetchLatest(ctx, srv.Client(), srv.URL, DefaultRepo)
	if err == nil {
		t.Fatalf("expected timeout error")
	}
}
