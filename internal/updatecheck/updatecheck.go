// Package updatecheck checks the latest published GitHub Release of SEAN
// against the running application version. It performs a read-only HTTPS GET
// against the GitHub Releases API and never downloads or installs artifacts.
package updatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultReleaseAPI is the GitHub Releases "latest" endpoint for SEAN.
	DefaultReleaseAPI = "https://api.github.com/repos/Jarcem/S.E.A.N./releases/latest"
	// Source labels where release metadata comes from.
	Source = "GitHub Releases"
	// maxReleaseBody bounds the API response body read into memory.
	maxReleaseBody = 1 << 20
	// DefaultTimeout is the HTTP timeout for one release check.
	DefaultTimeout = 8 * time.Second
)

// Result is the persisted, monitor-facing outcome of one update check.
type Result struct {
	CheckedAt       string `json:"checked_at,omitempty"`
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version,omitempty"`
	LatestTag       string `json:"latest_tag,omitempty"`
	ReleaseName     string `json:"release_name,omitempty"`
	LatestURL       string `json:"latest_url,omitempty"`
	PublishedAt     string `json:"published_at,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	Status          string `json:"status"` // ok | error | not_checked | disabled
	Error           string `json:"error,omitempty"`
	Source          string `json:"source"`
	ReleaseAPI      string `json:"release_api,omitempty"`
}

// Release is the subset of the GitHub Releases API payload SEAN consumes.
type Release struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Prerelease  bool   `json:"prerelease"`
	Draft       bool   `json:"draft"`
}

// Checker fetches and compares one GitHub Release.
type Checker struct {
	ReleaseAPI     string
	CurrentVersion string
	Token          string
	Client         *http.Client
	Now            func() time.Time
}

// New builds a Checker for currentVersion using the GitHub Releases API.
// SEAN_UPDATE_CHECK_URL and SEAN_UPDATE_CHECK_TOKEN are optional overrides for
// tests, mirrors or rate-limit relief.
func New(currentVersion string) *Checker {
	api := strings.TrimSpace(os.Getenv("SEAN_UPDATE_CHECK_URL"))
	if api == "" {
		api = DefaultReleaseAPI
	}
	return &Checker{
		ReleaseAPI:     api,
		CurrentVersion: currentVersion,
		Token:          strings.TrimSpace(os.Getenv("SEAN_UPDATE_CHECK_TOKEN")),
		Client:         &http.Client{Timeout: DefaultTimeout},
	}
}

func (c *Checker) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// NowForResult returns the checker clock time formatted as RFC3339.
func (c *Checker) NowForResult() string { return c.now().Format(time.RFC3339) }

// Check fetches the latest GitHub Release and compares its tag with the
// current version. A failed check still returns a Result with status=error so
// callers can persist and display the last error; it never panics or blocks
// longer than the client timeout / context.
func (c *Checker) Check(ctx context.Context) (Result, error) {
	current := "unknown"
	if c != nil {
		current = strings.TrimSpace(c.CurrentVersion)
	}
	res := Result{
		CheckedAt:      c.now().Format(time.RFC3339),
		CurrentVersion: current,
		Source:         Source,
		Status:         "error",
	}
	if c == nil {
		res.Error = "update checker is not configured"
		return res, errors.New(res.Error)
	}
	res.ReleaseAPI = c.ReleaseAPI
	if _, err := url.ParseRequestURI(c.ReleaseAPI); err != nil {
		res.Error = "invalid release API URL: " + err.Error()
		return res, errors.New(res.Error)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.ReleaseAPI, nil)
	if err != nil {
		res.Error = "build release request: " + err.Error()
		return res, errors.New(res.Error)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "sean-update-check/"+current)
	if strings.TrimSpace(c.Token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.Token))
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: DefaultTimeout}
	}
	httpResp, err := client.Do(req)
	if err != nil {
		res.Error = "request GitHub release: " + err.Error()
		return res, errors.New(res.Error)
	}
	defer httpResp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(httpResp.Body, maxReleaseBody))
	if readErr != nil {
		res.Error = "read GitHub release response: " + readErr.Error()
		return res, errors.New(res.Error)
	}
	if httpResp.StatusCode != http.StatusOK {
		res.Error = fmt.Sprintf("GitHub release API returned HTTP %d", httpResp.StatusCode)
		return res, errors.New(res.Error)
	}
	var rel Release
	if err := json.Unmarshal(raw, &rel); err != nil {
		res.Error = "decode GitHub release JSON: " + err.Error()
		return res, errors.New(res.Error)
	}
	tag := strings.TrimSpace(rel.TagName)
	if tag == "" {
		res.Error = "GitHub release has no tag_name"
		return res, errors.New(res.Error)
	}
	res.LatestTag = tag
	res.ReleaseName = strings.TrimSpace(rel.Name)
	res.LatestURL = strings.TrimSpace(rel.HTMLURL)
	res.PublishedAt = strings.TrimSpace(rel.PublishedAt)
	if rel.Draft || rel.Prerelease {
		res.Error = "latest GitHub release is a draft or pre-release"
		return res, errors.New(res.Error)
	}
	latest, err := NormalizeVersion(tag)
	if err != nil {
		res.Error = "invalid GitHub release tag: " + err.Error()
		return res, errors.New(res.Error)
	}
	res.LatestVersion = latest
	newer, err := IsNewer(current, tag)
	if err != nil {
		res.Error = "compare versions: " + err.Error()
		return res, errors.New(res.Error)
	}
	res.UpdateAvailable = newer
	res.Status = "ok"
	return res, nil
}

// NormalizeVersion strips an optional leading v/V and build metadata and
// returns the canonical dotted version (including any -pre release suffix).
func NormalizeVersion(raw string) (string, error) {
	v, err := parseVersion(raw)
	if err != nil {
		return "", err
	}
	out := fmt.Sprintf("%d.%d.%d", v.nums[0], v.nums[1], v.nums[2])
	if v.pre != "" {
		out += "-" + v.pre
	}
	return out, nil
}

// CompareVersions compares two semantic-ish versions and returns -1, 0 or 1.
// It accepts 1-3 numeric components and an optional leading v/V and -pre
// suffix; build metadata (+...) is ignored.
func CompareVersions(a, b string) (int, error) {
	va, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	vb, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if va.nums[i] < vb.nums[i] {
			return -1, nil
		}
		if va.nums[i] > vb.nums[i] {
			return 1, nil
		}
	}
	// A release without a pre-release suffix is newer than the same core
	// version with one (1.0.0 > 1.0.0-rc1).
	if va.pre == "" && vb.pre != "" {
		return 1, nil
	}
	if va.pre != "" && vb.pre == "" {
		return -1, nil
	}
	if va.pre == vb.pre {
		return 0, nil
	}
	if va.pre < vb.pre {
		return -1, nil
	}
	return 1, nil
}

// IsNewer reports whether candidate is newer than current.
func IsNewer(current, candidate string) (bool, error) {
	c, err := CompareVersions(candidate, current)
	if err != nil {
		return false, err
	}
	return c > 0, nil
}

type parsedVersion struct {
	nums [3]int
	pre  string
}

func parseVersion(raw string) (parsedVersion, error) {
	var out parsedVersion
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return out, fmt.Errorf("version %q is empty", raw)
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '-'); i >= 0 {
		out.pre = strings.TrimSpace(s[i+1:])
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return out, fmt.Errorf("version %q must have 1-3 numeric components", raw)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 0 {
			return out, fmt.Errorf("version %q has invalid numeric component %q", raw, p)
		}
		out.nums[i] = n
	}
	return out, nil
}
