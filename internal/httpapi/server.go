package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/shiguanglab/askable-service/internal/auth"
	"github.com/shiguanglab/askable-service/internal/billing"
	"github.com/shiguanglab/askable-service/internal/release"
	"github.com/shiguanglab/askable-service/internal/store"
)

// Server exposes cloud sync, the release feed, and telemetry ingest.
type Server struct {
	store         *store.Store
	identity      auth.Identity
	billing       billing.Lookup
	github        *release.GitHubFeed
	internalToken string
	mux           *http.ServeMux
}

// NewServer constructs the HTTP API.
func NewServer(st *store.Store, identity auth.Identity, plans billing.Lookup, github *release.GitHubFeed, internalToken string) *Server {
	s := &Server{
		store:         st,
		identity:      identity,
		billing:       plans,
		github:        github,
		internalToken: strings.TrimSpace(internalToken),
		mux:           http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /v1/releases/latest", s.handleLatestRelease)
	s.mux.HandleFunc("PUT /internal/v1/releases", s.handleUpsertRelease)
	s.mux.HandleFunc("GET /v1/sync/manifest", s.handleManifest)
	s.mux.HandleFunc("GET /v1/sync/snapshot", s.handleSnapshot)
	s.mux.HandleFunc("PUT /v1/sync/documents/{name}", s.handlePutDocument)
	s.mux.HandleFunc("POST /v1/sync/push", s.handlePush)
	s.mux.HandleFunc("POST /v1/telemetry/crash", s.handleCrash)
	s.mux.HandleFunc("POST /v1/telemetry/usage", s.handleUsage)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLatestRelease(w http.ResponseWriter, r *http.Request) {
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	if channel == "" {
		channel = "stable"
	}
	platform := strings.TrimSpace(r.URL.Query().Get("platform"))
	arch := strings.TrimSpace(r.URL.Query().Get("arch"))
	current := release.Normalize(r.URL.Query().Get("current"))

	items, err := s.store.Releases()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.github != nil {
		if remote, ghErr := s.github.Releases(r.Context()); ghErr == nil {
			items = append(items, remote...)
		}
	}
	rel, asset, ok := release.Pick(items, channel, platform, arch)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"current":         current,
			"updateAvailable": false,
			"channel":         channel,
			"message":         "暂无可用安装包",
		})
		return
	}
	available := current == "" || release.Compare(rel.Version, current) > 0
	writeJSON(w, http.StatusOK, map[string]any{
		"current":         current,
		"latest":          rel.Version,
		"channel":         rel.Channel,
		"updateAvailable": available,
		"download":        asset.URL,
		"sha256":          asset.SHA256,
		"notes":           rel.Notes,
		"publishedAt":     rel.PublishedAt,
		"platform":        asset.Platform,
		"arch":            asset.Arch,
	})
}

func (s *Server) handleUpsertRelease(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeInternal(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var rel store.Release
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&rel); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.store.UpsertRelease(rel); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	sub, plan, quota, ok := s.requireSync(w, r)
	if !ok {
		return
	}
	man, err := s.store.Manifest(sub)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plan":       plan,
		"quotaBytes": quota,
		"manifest":   man,
	})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	sub, plan, quota, ok := s.requireSync(w, r)
	if !ok {
		return
	}
	man, err := s.store.Snapshot(sub)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plan":       plan,
		"quotaBytes": quota,
		"manifest":   man,
	})
}

func (s *Server) handlePutDocument(w http.ResponseWriter, r *http.Request) {
	sub, _, quota, ok := s.requireSync(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	var body struct {
		BaseRevision int64           `json:"baseRevision"`
		DeviceID     string          `json:"deviceId"`
		Content      json.RawMessage `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 9<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	doc, man, err := s.store.Put(sub, name, body.BaseRevision, body.DeviceID, body.Content, quota)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":    "conflict",
				"document": doc,
				"manifest": man,
			})
			return
		}
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"document": doc, "manifest": man})
}

func (s *Server) handlePush(w http.ResponseWriter, r *http.Request) {
	sub, plan, quota, ok := s.requireSync(w, r)
	if !ok {
		return
	}
	var body struct {
		DeviceID  string `json:"deviceId"`
		Documents []struct {
			Name         string          `json:"name"`
			BaseRevision int64           `json:"baseRevision"`
			Content      json.RawMessage `json:"content"`
		} `json:"documents"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	results := make([]map[string]any, 0, len(body.Documents))
	conflict := false
	for _, item := range body.Documents {
		doc, man, err := s.store.Put(sub, item.Name, item.BaseRevision, body.DeviceID, item.Content, quota)
		switch {
		case err == nil:
			results = append(results, map[string]any{"name": item.Name, "ok": true, "document": doc, "revision": man.Revision})
		case errors.Is(err, store.ErrConflict):
			conflict = true
			results = append(results, map[string]any{"name": item.Name, "ok": false, "error": "conflict", "document": doc})
		default:
			writeStoreErr(w, err)
			return
		}
	}
	man, err := s.store.Manifest(sub)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	status := http.StatusOK
	if conflict {
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]any{
		"plan":       plan,
		"quotaBytes": quota,
		"conflict":   conflict,
		"results":    results,
		"manifest":   man,
	})
}

func (s *Server) handleCrash(w http.ResponseWriter, r *http.Request) {
	s.ingestTelemetry(w, r, "crash", 256<<10)
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	s.ingestTelemetry(w, r, "usage", 32<<10)
}

func (s *Server) ingestTelemetry(w http.ResponseWriter, r *http.Request, kind string, limit int64) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body failed")
		return
	}
	if int64(len(raw)) > limit {
		writeErr(w, http.StatusRequestEntityTooLarge, "payload too large")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	payload["receivedAt"] = time.Now().UTC()
	payload["kind"] = kind
	if sub := auth.OptionalSubject(s.identity, r); sub != "" {
		payload["subject"] = sub
	}
	if err := s.store.AppendTelemetry(kind, payload); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) requireSync(w http.ResponseWriter, r *http.Request) (string, string, int64, bool) {
	sub, err := s.identity.Subject(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err.Error())
		return "", "", 0, false
	}
	if s.billing == nil {
		writeErr(w, http.StatusServiceUnavailable, "billing lookup is not configured")
		return "", "", 0, false
	}
	ent, err := s.billing.Entitlement(r.Context(), sub)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "billing entitlement unavailable")
		return "", "", 0, false
	}
	enabled, quota := billing.QuotaBytes(ent.Tier)
	if !enabled {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error": "ERR_PLAN_REQUIRED:pro:cloud.sync",
			"plan":  ent.Tier,
		})
		return "", "", 0, false
	}
	return sub, ent.Tier, quota, true
}

func (s *Server) authorizeInternal(r *http.Request) bool {
	got := r.Header.Get("X-SG-Askable-Internal-Token")
	if s.internalToken == "" || subtle.ConstantTimeCompare([]byte(got), []byte(s.internalToken)) != 1 {
		return false
	}
	return true
}

func writeStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrQuota):
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "ERR_QUOTA_EXCEEDED:cloud.storage"})
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
