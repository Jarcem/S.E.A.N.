package wiki

import (
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
}

func newStore(t *testing.T) *Store {
	t.Helper()
	requireGit(t)
	s, err := New(filepath.Join(t.TempDir(), "wiki"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWriteReadLogRollback(t *testing.T) {
	s := newStore(t)

	h1, err := s.Write("node-1", "version one\n", map[string]string{"author": "alice"})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := s.Write("node-1", "version two", map[string]string{"author": "bob"})
	if err != nil {
		t.Fatal(err)
	}
	if h1 == h2 {
		t.Fatal("expected distinct commits")
	}

	content, hash, err := s.Read("node-1")
	if err != nil {
		t.Fatal(err)
	}
	if content != "version two" || hash != h2 {
		t.Fatalf("content/hash = %q/%q", content, hash)
	}

	versions, err := s.Log("node-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 {
		t.Fatalf("got %d versions", len(versions))
	}
	if versions[0].CommitHash != h2 || versions[1].CommitHash != h1 {
		t.Fatalf("log order = %+v", versions)
	}
	if versions[0].Message == "" || versions[1].Message == "" {
		t.Fatal("expected commit messages")
	}

	if err := s.Rollback("node-1", h1); err != nil {
		t.Fatal(err)
	}
	content, hash, err = s.Read("node-1")
	if err != nil {
		t.Fatal(err)
	}
	if content != "version one\n" || hash != h1 {
		t.Fatalf("after rollback content/hash = %q/%q", content, hash)
	}
}

func TestListAndReadVersion(t *testing.T) {
	s := newStore(t)
	if nodes, err := s.List(); err != nil || len(nodes) != 0 {
		t.Fatalf("empty List = %v, %v", nodes, err)
	}
	h1, err := s.Write("a", "version one\n", map[string]string{"knowledge_id": "k1", "version": "1"})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := s.Write("a", "version two\n", map[string]string{"knowledge_id": "k1", "version": "2"})
	if err != nil {
		t.Fatal(err)
	}
	hb, err := s.Write("b", "node b\n", map[string]string{"knowledge_id": "k2", "version": "1"})
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 {
		t.Fatalf("got %d nodes: %+v", len(nodes), nodes)
	}
	byID := map[string]Node{}
	for _, n := range nodes {
		byID[n.NodeID] = n
	}
	if byID["a"].CommitHash != h2 || byID["a"].Meta["version"] != "2" || byID["b"].CommitHash != hb {
		t.Fatalf("unexpected nodes: %+v", nodes)
	}
	if byID["a"].Timestamp.IsZero() || byID["a"].Meta["node_id"] != "a" {
		t.Fatalf("node metadata missing: %+v", byID["a"])
	}
	old, err := s.ReadVersion("a", h1)
	if err != nil {
		t.Fatal(err)
	}
	if old != "version one\n" {
		t.Fatalf("old version content = %q", old)
	}
	if _, err := s.ReadVersion("a", hb); err == nil {
		t.Fatal("reading another node's commit should fail")
	}
	if _, err := s.ReadVersion("missing", h1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing node err = %v", err)
	}
}

func TestNodesAreIsolated(t *testing.T) {
	s := newStore(t)
	if _, err := s.Write("a", "aaa", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write("b", "bbb", nil); err != nil {
		t.Fatal(err)
	}
	ca, _, _ := s.Read("a")
	cb, _, _ := s.Read("b")
	if ca != "aaa" || cb != "bbb" {
		t.Fatalf("a=%q b=%q", ca, cb)
	}
}

func TestReadNotFound(t *testing.T) {
	s := newStore(t)
	if _, _, err := s.Read("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	if _, err := s.Log("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	if err := s.Rollback("missing", "0000000000000000000000000000000000000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func TestRollbackRejectsNonAncestor(t *testing.T) {
	s := newStore(t)
	ha, err := s.Write("a", "one", nil)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := s.Write("b", "two", nil)
	if err != nil {
		t.Fatal(err)
	}
	// ha belongs to node a; it is not an ancestor of node b.
	if err := s.Rollback("b", ha); err == nil {
		t.Fatal("expected non-ancestor error")
	}
	if err := s.Rollback("b", hb); err != nil {
		t.Fatalf("rollback to tip: %v", err)
	}
}

func TestNewRequiresPath(t *testing.T) {
	requireGit(t)
	if _, err := New(""); err == nil {
		t.Fatal("expected error for empty path")
	}
}
