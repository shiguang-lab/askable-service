package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shiguanglab/askable-service/internal/billing"
	"github.com/shiguanglab/askable-service/internal/store"
)

type headerIdentity struct{}

func (headerIdentity) Subject(r *http.Request) (string, error) {
	sub := r.Header.Get("X-Test-Subject")
	if sub == "" {
		return "", errString("missing authentication token")
	}
	return sub, nil
}

type errString string

func (e errString) Error() string { return string(e) }

func testServer(t *testing.T, tier string) *Server {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return NewServer(st, headerIdentity{}, billing.StaticLookup{Tier: tier}, nil, "internal-secret")
}

func TestSyncConflictAndQuota(t *testing.T) {
	srv := testServer(t, "pro")
	put := func(base int64, body string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]any{
			"baseRevision": base,
			"deviceId":     "dev-1",
			"content":      json.RawMessage(body),
		})
		req := httptest.NewRequest(http.MethodPut, "/v1/sync/documents/collections", bytes.NewReader(payload))
		req.Header.Set("X-Test-Subject", "user-1")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	if rec := put(0, `[{"id":"a"}]`); rec.Code != http.StatusOK {
		t.Fatalf("first put: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(0, `[{"id":"b"}]`); rec.Code != http.StatusConflict {
		t.Fatalf("stale put: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(1, `[{"id":"b"}]`); rec.Code != http.StatusOK {
		t.Fatalf("second put: %d %s", rec.Code, rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/sync/manifest", nil)
	req.Header.Set("X-Test-Subject", "user-1")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest: %d %s", rec.Code, rec.Body.String())
	}
}

func TestFreePlanCannotSync(t *testing.T) {
	srv := testServer(t, "free")
	req := httptest.NewRequest(http.MethodGet, "/v1/sync/manifest", nil)
	req.Header.Set("X-Test-Subject", "user-1")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("free sync: %d %s", rec.Code, rec.Body.String())
	}
}

func TestReleaseFeed(t *testing.T) {
	srv := testServer(t, "pro")
	body, _ := json.Marshal(store.Release{
		Version: "1.2.0",
		Channel: "stable",
		Assets: []store.Asset{{
			Platform: "darwin",
			Arch:     "arm64",
			URL:      "https://example.test/Askable-1.2.0-darwin-arm64.zip",
			SHA256:   "abc",
		}},
	})
	req := httptest.NewRequest(http.MethodPut, "/internal/v1/releases", bytes.NewReader(body))
	req.Header.Set("X-SG-Askable-Internal-Token", "internal-secret")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upsert: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/releases/latest?channel=stable&platform=darwin&arch=arm64&current=1.0.0", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("latest: %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["updateAvailable"] != true || got["latest"] != "1.2.0" {
		t.Fatalf("unexpected latest: %#v", got)
	}
}

func TestTelemetryAcceptsAnonymousUsage(t *testing.T) {
	srv := testServer(t, "free")
	req := httptest.NewRequest(http.MethodPost, "/v1/telemetry/usage", bytes.NewReader([]byte(`{"event":"app_start","version":"1.0.0"}`)))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("usage: %d %s", rec.Code, rec.Body.String())
	}
}
