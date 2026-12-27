// Package wiki stores versioned node content in a local bare git repository.
// Each node is a file named "content" tracked on its own ref under
// refs/wiki/; the ref name is the SHA-256 of the nodeID so arbitrary
// identifiers are supported without ref-name escaping. Node metadata is
// recorded as the JSON commit message. Write/Read/Log/Rollback operate on the
// commit history of a single node, so rollback restores any ancestor without
// affecting other nodes.
package wiki

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ErrGitUnavailable is returned by New when the git executable is missing.
var ErrGitUnavailable = errors.New("wiki: git executable not found")

// ErrNotFound is returned when a node has no recorded version.
var ErrNotFound = errors.New("wiki: node not found")

// Version is one recorded state of a node.
type Version struct {
	CommitHash string
	Timestamp  time.Time
	Message    string
}

// Store is a bare git repository bound to one directory (e.g. data/wiki).
type Store struct {
	repoDir string
}

// New opens, or initializes, a bare git repository at path. It fails with
// ErrGitUnavailable when git cannot be found on PATH.
func New(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("wiki: repository path is empty")
	}
	if _, err := exec.LookPath("git"); err != nil {
		return nil, fmt.Errorf("%w: git is required", ErrGitUnavailable)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("wiki: resolve path: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("wiki: create repository directory: %w", err)
	}
	if _, err := os.Stat(filepath.Join(abs, "HEAD")); err != nil {
		cmd := exec.Command("git", "init", "--bare", "-q", abs)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("wiki: git init: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return &Store{repoDir: abs}, nil
}

// command builds a git command bound to the repository and pins a committer
// identity so commit-tree works on machines without a global user config.
func (s *Store) command(args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=SEAN",
		"GIT_AUTHOR_EMAIL=sean@local",
		"GIT_COMMITTER_NAME=SEAN",
		"GIT_COMMITTER_EMAIL=sean@local",
	)
	return cmd
}

// git runs a git command and returns its trimmed stdout.
func (s *Store) git(args ...string) (string, error) {
	full := append([]string{"--git-dir=" + s.repoDir}, args...)
	cmd := s.command(full...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("wiki: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// gitRaw is git without trimming stdout, for reading exact node content.
func (s *Store) gitRaw(args ...string) (string, error) {
	full := append([]string{"--git-dir=" + s.repoDir}, args...)
	cmd := s.command(full...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("wiki: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// gitInput runs a git command that reads data from stdin (hash-object,
// mktree) and returns its trimmed stdout.
func (s *Store) gitInput(args []string, stdin string) (string, error) {
	full := append([]string{"--git-dir=" + s.repoDir}, args...)
	cmd := s.command(full...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("wiki: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// ref maps a nodeID to its ref name under refs/wiki/.
func ref(nodeID string) string {
	sum := sha256.Sum256([]byte(nodeID))
	return "refs/wiki/" + hex.EncodeToString(sum[:])
}

// Write records content as a new version of nodeID and returns the commit
// hash. meta is stored (together with nodeID) as the JSON commit message.
func (s *Store) Write(nodeID, content string, meta map[string]string) (string, error) {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return "", errors.New("wiki: nodeID is empty")
	}
	nodeRef := ref(nodeID)

	blob, err := s.gitInput([]string{"hash-object", "-w", "--stdin"}, content)
	if err != nil {
		return "", err
	}
	entry := fmt.Sprintf("100644 blob %s\tcontent\n", blob)
	tree, err := s.gitInput([]string{"mktree"}, entry)
	if err != nil {
		return "", err
	}

	parent := ""
	if p, err := s.git("rev-parse", "--verify", "--quiet", nodeRef); err == nil && p != "" {
		parent = p
	}

	msg, err := commitMessage(nodeID, meta)
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	args = append(args, "-m", msg)
	commit, err := s.git(args...)
	if err != nil {
		return "", err
	}
	if _, err := s.git("update-ref", nodeRef, commit); err != nil {
		return "", err
	}
	return commit, nil
}

func commitMessage(nodeID string, meta map[string]string) (string, error) {
	m := make(map[string]string, len(meta)+1)
	m["node_id"] = nodeID
	for k, v := range meta {
		if k != "" {
			m[k] = v
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("wiki: encode metadata: %w", err)
	}
	return string(b), nil
}

// Read returns the current content and commit hash of nodeID.
func (s *Store) Read(nodeID string) (string, string, error) {
	nodeRef := ref(nodeID)
	content, err := s.gitRaw("cat-file", "blob", nodeRef+":content")
	if err != nil {
		return "", "", fmt.Errorf("%w: %s", ErrNotFound, nodeID)
	}
	hash, err := s.git("rev-parse", nodeRef)
	if err != nil {
		return "", "", fmt.Errorf("%w: %s", ErrNotFound, nodeID)
	}
	return content, hash, nil
}

// Node describes one current entry in the bare wiki repository.
type Node struct {
	NodeID     string
	CommitHash string
	Timestamp  time.Time
	Meta       map[string]string
}

// List returns every wiki node at its current commit, newest first. The node
// metadata is decoded from the JSON commit message written by Write.
func (s *Store) List() ([]Node, error) {
	out, err := s.git("for-each-ref", "--format=%(refname)%09%(objectname)", "refs/wiki")
	if err != nil {
		return nil, err
	}
	nodes := make([]Node, 0)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		commit := strings.TrimSpace(parts[1])
		info, err := s.git("show", "-s", "--format=%ct%x09%B", commit)
		if err != nil {
			return nil, err
		}
		ip := strings.SplitN(info, "\t", 2)
		if len(ip) != 2 {
			return nil, fmt.Errorf("wiki: unexpected show output for %s", commit)
		}
		sec, err := strconv.ParseInt(strings.TrimSpace(ip[0]), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("wiki: parse timestamp for %s: %w", commit, err)
		}
		meta := map[string]string{}
		if err := json.Unmarshal([]byte(strings.TrimSpace(ip[1])), &meta); err != nil {
			return nil, fmt.Errorf("wiki: parse metadata for %s: %w", commit, err)
		}
		nodeID := strings.TrimSpace(meta["node_id"])
		if nodeID == "" {
			return nil, fmt.Errorf("wiki: commit %s has no node_id metadata", commit)
		}
		nodes = append(nodes, Node{NodeID: nodeID, CommitHash: commit, Timestamp: time.Unix(sec, 0).UTC(), Meta: meta})
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Timestamp.Equal(nodes[j].Timestamp) {
			return nodes[i].NodeID < nodes[j].NodeID
		}
		return nodes[i].Timestamp.After(nodes[j].Timestamp)
	})
	return nodes, nil
}

// ReadVersion returns the content at one ancestor commit of nodeID. The commit
// must belong to the node's own history, so callers cannot read arbitrary refs.
func (s *Store) ReadVersion(nodeID, commitHash string) (string, error) {
	nodeID = strings.TrimSpace(nodeID)
	commitHash = strings.TrimSpace(commitHash)
	if nodeID == "" || commitHash == "" {
		return "", errors.New("wiki: nodeID and commitHash are required")
	}
	nodeRef := ref(nodeID)
	if _, err := s.git("rev-parse", "--verify", "--quiet", nodeRef); err != nil {
		return "", fmt.Errorf("%w: %s", ErrNotFound, nodeID)
	}
	if _, err := s.git("merge-base", "--is-ancestor", commitHash, nodeRef); err != nil {
		return "", fmt.Errorf("wiki: commit %s is not an ancestor of %s", commitHash, nodeID)
	}
	content, err := s.gitRaw("cat-file", "blob", commitHash+":content")
	if err != nil {
		return "", err
	}
	return content, nil
}

// Log returns the version history of nodeID, newest first.
func (s *Store) Log(nodeID string) ([]Version, error) {
	nodeRef := ref(nodeID)
	out, err := s.git("log", "--format=%H%x09%ct%x09%s", nodeRef)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, nodeID)
	}
	versions := parseLog(out)
	if len(versions) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, nodeID)
	}
	return versions, nil
}

func parseLog(out string) []Version {
	lines := strings.Split(out, "\n")
	versions := make([]Version, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		sec, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			continue
		}
		versions = append(versions, Version{
			CommitHash: parts[0],
			Timestamp:  time.Unix(sec, 0).UTC(),
			Message:    parts[2],
		})
	}
	return versions
}

// Rollback moves nodeID to commitHash, which must be an ancestor of (or equal
// to) the node's current version.
func (s *Store) Rollback(nodeID, commitHash string) error {
	nodeRef := ref(nodeID)
	commitHash = strings.TrimSpace(commitHash)
	if commitHash == "" {
		return errors.New("wiki: commitHash is empty")
	}
	tip, err := s.git("rev-parse", nodeRef)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrNotFound, nodeID)
	}
	if _, err := s.git("rev-parse", "--verify", "--quiet", commitHash+"^{commit}"); err != nil {
		return fmt.Errorf("wiki: commit %s not found", commitHash)
	}
	if _, err := s.git("merge-base", "--is-ancestor", commitHash, tip); err != nil {
		return fmt.Errorf("wiki: commit %s is not an ancestor of %s", commitHash, nodeID)
	}
	_, err = s.git("update-ref", nodeRef, commitHash)
	return err
}

// Delete removes the node's current ref from the wiki namespace. Git history
// is append-only so earlier commits remain in the object database, but the node
// is no longer listed or readable. It is used to roll back a Create patch that
// had no previous version to return to.
func (s *Store) Delete(nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return errors.New("wiki: nodeID is empty")
	}
	nodeRef := ref(nodeID)
	if _, err := s.git("rev-parse", "--verify", "--quiet", nodeRef); err != nil {
		return fmt.Errorf("%w: %s", ErrNotFound, nodeID)
	}
	if _, err := s.git("update-ref", "-d", nodeRef); err != nil {
		return err
	}
	return nil
}
