// Package archive defines the retention archive boundary (R-05).
//
// Only the local filesystem backend is implemented. The OSS backend is a
// reserved stub: it never opens a network connection, never fakes success and
// always returns ErrOSSNotConnected so callers fail before deleting database
// rows. Wiring a real OSS SDK/signing/upload flow is intentionally out of scope
// for M1.1-A.
package archive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// BackendLocal writes archives under the configured data directory.
	BackendLocal = "local"
	// BackendOSS is reserved for a future OSS integration.
	BackendOSS = "oss"
	// AuditKind is the archive kind used by the audit retention pass. The
	// local backend stores it under <dataDir>/audit-archive.
	AuditKind = "audit-archive"
)

// ErrOSSNotConnected is returned by the reserved OSS stub. It is always
// returned explicitly; no network request is attempted and no success is
// simulated.
var ErrOSSNotConnected = errors.New("OSS 归档未对接（预留）：未发起网络请求，审计行未删除")

// Archiver stores an archive payload and returns its location. kind is the
// archive category (for example AuditKind) and name is the file/object name.
type Archiver interface {
	Store(ctx context.Context, kind, name string, data []byte) (location string, err error)
	Backend() string
}

// Config selects the archive backend. The OSS fields are accepted and stored
// for the reserved configuration surface but are not used for any network I/O.
type Config struct {
	Backend            string
	DataDir            string
	OSSEndpoint        string
	OSSBucket          string
	OSSRegion          string
	OSSPrefix          string
	OSSAccessKeyID     string
	OSSAccessKeySecret string
}

// New builds the archiver for cfg.Backend. An empty backend defaults to local.
func New(cfg Config) (Archiver, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Backend)) {
	case "", BackendLocal:
		return NewLocal(cfg.DataDir), nil
	case BackendOSS:
		return NewOSS(cfg), nil
	default:
		return nil, fmt.Errorf("archive: unsupported backend %q", cfg.Backend)
	}
}

// LocalArchiver writes archive payloads under <dataDir>/<kind>/<name>.
type LocalArchiver struct {
	dataDir string
}

// NewLocal returns a local filesystem archiver rooted at dataDir.
func NewLocal(dataDir string) *LocalArchiver {
	return &LocalArchiver{dataDir: dataDir}
}

// Backend returns the configured backend name.
func (a *LocalArchiver) Backend() string { return BackendLocal }

// Store writes data atomically to <dataDir>/<kind>/<name> and returns the full
// path. kind and name must be single path segments: separators and traversal
// are rejected so an archive name can never escape dataDir.
func (a *LocalArchiver) Store(ctx context.Context, kind, name string, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(a.dataDir) == "" {
		return "", errors.New("archive: data directory is required for local backend")
	}
	kind = strings.TrimSpace(kind)
	name = strings.TrimSpace(name)
	if kind == "" {
		return "", errors.New("archive: kind is required")
	}
	if name == "" {
		return "", errors.New("archive: name is required")
	}
	for _, segment := range []string{kind, name} {
		if err := validateSegment(segment); err != nil {
			return "", err
		}
	}
	dir := filepath.Join(a.dataDir, kind)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("archive: create directory: %w", err)
	}
	// Write to a temp file in the same directory and rename so a crash or
	// short write never leaves a truncated archive that looks complete.
	tmp, err := os.CreateTemp(dir, ".archive-*.tmp")
	if err != nil {
		return "", fmt.Errorf("archive: create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("archive: write temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("archive: close temp file: %w", err)
	}
	path := filepath.Join(dir, name)
	if err := os.Rename(tmpName, path); err != nil {
		return "", fmt.Errorf("archive: finalize archive file: %w", err)
	}
	cleanup = false
	return path, nil
}

func validateSegment(segment string) error {
	if segment == "." || segment == ".." || segment == string(filepath.Separator) {
		return fmt.Errorf("archive: invalid path segment %q", segment)
	}
	if strings.ContainsAny(segment, `/\`) || strings.ContainsRune(segment, '\x00') {
		return fmt.Errorf("archive: path segment %q contains a path separator", segment)
	}
	if filepath.Base(segment) != segment {
		return fmt.Errorf("archive: invalid path segment %q", segment)
	}
	return nil
}

// OSSArchiver is the reserved OSS stub. It holds the configured values only
// for a future implementation and performs no network operations.
type OSSArchiver struct {
	cfg Config
}

// NewOSS returns the reserved OSS stub for cfg.
func NewOSS(cfg Config) *OSSArchiver { return &OSSArchiver{cfg: cfg} }

// Backend returns the configured backend name.
func (a *OSSArchiver) Backend() string { return BackendOSS }

// Store always fails with ErrOSSNotConnected. It intentionally does not read
// the network, resolve credentials or pretend the archive succeeded, so the
// caller cannot delete audit rows it failed to archive.
func (a *OSSArchiver) Store(ctx context.Context, kind, name string, data []byte) (string, error) {
	return "", fmt.Errorf("%w (kind=%s name=%s)", ErrOSSNotConnected, kind, name)
}
