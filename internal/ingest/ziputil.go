package ingest

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"strings"
)

// Defensive limits for OOXML containers. They are far above normal business
// documents but stop a small crafted archive from expanding without bound.
const (
	maxZipEntries   = 50000
	maxZipPartBytes = 128 << 20
)

func zipReader(data []byte) (*zip.Reader, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(zr.File) > maxZipEntries {
		return nil, fmt.Errorf("archive contains %d entries (limit %d)", len(zr.File), maxZipEntries)
	}
	return zr, nil
}

// normalizedZipName tolerates the leading "./" or "/" some writers emit.
func normalizedZipName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	for strings.HasPrefix(name, "./") {
		name = name[2:]
	}
	return strings.TrimPrefix(name, "/")
}

func findZipPart(zr *zip.Reader, name string) *zip.File {
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if normalizedZipName(f.Name) == name {
			return f
		}
	}
	return nil
}

// readZipPart reads a single archive member up to limit bytes. It checks both
// the declared uncompressed size and the number of bytes actually produced so
// a forged header cannot bypass the cap.
func readZipPart(f *zip.File, limit int64) ([]byte, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("invalid read limit %d", limit)
	}
	if f.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("part %q is too large (%d bytes, limit %d)", f.Name, f.UncompressedSize64, limit)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("part %q exceeds the %d byte limit", f.Name, limit)
	}
	return data, nil
}
