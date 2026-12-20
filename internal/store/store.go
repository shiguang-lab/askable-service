package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNotFound is returned when a document or user workspace does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict is returned when a write is based on a stale revision.
	ErrConflict = errors.New("conflict")
	// ErrQuota is returned when a write would exceed the plan storage quota.
	ErrQuota = errors.New("quota exceeded")
	// ErrInvalid is returned for a rejected document name or payload.
	ErrInvalid = errors.New("invalid")
)

var subjectPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// AllowedDocuments are the workspace files cloud sync accepts.
var AllowedDocuments = map[string]struct{}{
	"environments":       {},
	"collections":        {},
	"collection_folders": {},
	"collection_meta":    {},
	"spec_folders":       {},
	"specs":              {},
	"rewrites":           {},
	"scripts":            {},
	"interception":       {},
}

const maxDocumentBytes = 8 << 20

// Document is one synced workspace file.
type Document struct {
	Name      string          `json:"name"`
	Revision  int64           `json:"revision"`
	UpdatedAt time.Time       `json:"updatedAt"`
	SHA256    string          `json:"sha256"`
	Size      int64           `json:"size"`
	DeviceID  string          `json:"deviceId,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
}

// Manifest summarizes a user's cloud workspace.
type Manifest struct {
	Revision  int64      `json:"revision"`
	UpdatedAt time.Time  `json:"updatedAt"`
	Bytes     int64      `json:"bytes"`
	Documents []Document `json:"documents"`
}

// Asset is one downloadable installer.
type Asset struct {
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
	URL      string `json:"url"`
	SHA256   string `json:"sha256,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

// Release is a published desktop build.
type Release struct {
	Version     string    `json:"version"`
	Channel     string    `json:"channel"`
	Notes       string    `json:"notes,omitempty"`
	PublishedAt time.Time `json:"publishedAt"`
	Assets      []Asset   `json:"assets"`
}

type userState struct {
	Revision  int64                `json:"revision"`
	UpdatedAt time.Time            `json:"updatedAt"`
	Documents map[string]Document  `json:"documents"`
}

// Store persists sync documents, releases, and telemetry on disk.
type Store struct {
	mu      sync.Mutex
	dataDir string
}

// Open creates the data directory.
func Open(dataDir string) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "data"
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	return &Store{dataDir: dataDir}, nil
}

// Manifest returns document metadata without content.
func (s *Store) Manifest(subject string) (Manifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadUserLocked(subject)
	if err != nil {
		return Manifest{}, err
	}
	return manifestOf(state), nil
}

// Snapshot returns every document including content.
func (s *Store) Snapshot(subject string) (Manifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadUserLocked(subject)
	if err != nil {
		return Manifest{}, err
	}
	man := manifestOf(state)
	for i := range man.Documents {
		doc := state.Documents[man.Documents[i].Name]
		man.Documents[i].Content = doc.Content
	}
	return man, nil
}

// Put writes one document when baseRevision matches the stored revision.
// quotaBytes < 0 means unlimited. A missing document accepts baseRevision 0.
func (s *Store) Put(subject, name string, baseRevision int64, deviceID string, content json.RawMessage, quotaBytes int64) (Document, Manifest, error) {
	if _, ok := AllowedDocuments[name]; !ok {
		return Document{}, Manifest{}, fmt.Errorf("%w: unknown document", ErrInvalid)
	}
	if !json.Valid(content) {
		return Document{}, Manifest{}, fmt.Errorf("%w: content must be json", ErrInvalid)
	}
	if len(content) > maxDocumentBytes {
		return Document{}, Manifest{}, fmt.Errorf("%w: document too large", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadUserLocked(subject)
	if err != nil {
		return Document{}, Manifest{}, err
	}
	current, exists := state.Documents[name]
	if exists && current.Revision != baseRevision {
		return current, manifestOf(state), ErrConflict
	}
	if !exists && baseRevision != 0 {
		return Document{Name: name}, manifestOf(state), ErrConflict
	}
	sum := sha256.Sum256(content)
	next := Document{
		Name:      name,
		Revision:  current.Revision + 1,
		UpdatedAt: time.Now().UTC(),
		SHA256:    hex.EncodeToString(sum[:]),
		Size:      int64(len(content)),
		DeviceID:  strings.TrimSpace(deviceID),
		Content:   append(json.RawMessage(nil), content...),
	}
	if !exists {
		next.Revision = 1
	}
	used := manifestOf(state).Bytes - current.Size + next.Size
	if quotaBytes >= 0 && used > quotaBytes {
		return Document{}, manifestOf(state), ErrQuota
	}
	if state.Documents == nil {
		state.Documents = map[string]Document{}
	}
	state.Documents[name] = next
	state.Revision++
	state.UpdatedAt = next.UpdatedAt
	if err := s.saveUserLocked(subject, state); err != nil {
		return Document{}, Manifest{}, err
	}
	meta := next
	meta.Content = nil
	return meta, manifestOf(state), nil
}

// Releases returns published desktop releases, newest first.
func (s *Store) Releases() ([]Release, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadReleasesLocked()
}

// UpsertRelease stores or replaces a release by version and channel.
func (s *Store) UpsertRelease(rel Release) error {
	rel.Version = strings.TrimSpace(rel.Version)
	rel.Channel = strings.ToLower(strings.TrimSpace(rel.Channel))
	if rel.Version == "" {
		return fmt.Errorf("%w: version required", ErrInvalid)
	}
	if rel.Channel == "" {
		rel.Channel = "stable"
	}
	if rel.PublishedAt.IsZero() {
		rel.PublishedAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	items, err := s.loadReleasesLocked()
	if err != nil {
		return err
	}
	replaced := false
	for i, item := range items {
		if item.Version == rel.Version && item.Channel == rel.Channel {
			items[i] = rel
			replaced = true
			break
		}
	}
	if !replaced {
		items = append(items, rel)
	}
	return writeJSON(filepath.Join(s.dataDir, "releases.json"), items)
}

// AppendTelemetry appends one JSON line under telemetry/{kind}/YYYYMMDD.jsonl.
func (s *Store) AppendTelemetry(kind string, payload any) error {
	if kind != "crash" && kind != "usage" {
		return fmt.Errorf("%w: telemetry kind", ErrInvalid)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(s.dataDir, "telemetry", kind)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, time.Now().UTC().Format("20060102")+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(raw, '\n'))
	return err
}

func (s *Store) loadUserLocked(subject string) (userState, error) {
	if !subjectPattern.MatchString(subject) {
		return userState{}, fmt.Errorf("%w: subject", ErrInvalid)
	}
	path := filepath.Join(s.dataDir, "users", subject, "workspace.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return userState{Documents: map[string]Document{}}, nil
		}
		return userState{}, err
	}
	var state userState
	if err := json.Unmarshal(data, &state); err != nil {
		return userState{}, err
	}
	if state.Documents == nil {
		state.Documents = map[string]Document{}
	}
	return state, nil
}

func (s *Store) saveUserLocked(subject string, state userState) error {
	dir := filepath.Join(s.dataDir, "users", subject)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, "workspace.json"), state)
}

func (s *Store) loadReleasesLocked() ([]Release, error) {
	data, err := os.ReadFile(filepath.Join(s.dataDir, "releases.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Release{}, nil
		}
		return nil, err
	}
	var items []Release
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, err
	}
	if items == nil {
		items = []Release{}
	}
	return items, nil
}

func manifestOf(state userState) Manifest {
	man := Manifest{Revision: state.Revision, UpdatedAt: state.UpdatedAt, Documents: []Document{}}
	names := make([]string, 0, len(state.Documents))
	for name := range state.Documents {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		doc := state.Documents[name]
		man.Bytes += doc.Size
		man.Documents = append(man.Documents, Document{
			Name:      doc.Name,
			Revision:  doc.Revision,
			UpdatedAt: doc.UpdatedAt,
			SHA256:    doc.SHA256,
			Size:      doc.Size,
			DeviceID:  doc.DeviceID,
		})
	}
	return man
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
