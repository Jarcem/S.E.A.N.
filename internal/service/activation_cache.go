package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/activation"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// activationCacheTTL is the fallback freshness window for the hot graph cache
// (design §7.3): event-driven invalidation is primary, TTL is the safety net.
var activationCacheTTL = 60 * time.Second

// activationCache is the hot in-memory layer of the three-layer SNN weight
// store. The durable DB layer remains the source of truth; a versioned snapshot
// file is the cold layer used to warm the cache and recover quickly after restart.
type activationCache struct {
	mu        sync.Mutex
	graph     activation.Graph
	ready     bool
	expiresAt time.Time
}

func (c *activationCache) get() (activation.Graph, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ready {
		return nil, false
	}
	if !c.expiresAt.IsZero() && time.Now().After(c.expiresAt) {
		c.ready = false
		c.graph = nil
		return nil, false
	}
	return c.graph, true
}

func (c *activationCache) set(g activation.Graph) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.graph = g
	c.ready = true
	c.expiresAt = time.Now().Add(activationCacheTTL)
}

func (c *activationCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ready = false
	c.graph = nil
	c.expiresAt = time.Time{}
}

func (s *Service) activationGraph(ctx context.Context) (activation.Graph, error) {
	if g, ok := s.acache.get(); ok {
		return g, nil
	}
	edges, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return activation.Graph{}, err
	}
	g := buildActivationGraph(edges)
	s.acache.set(g)
	return g, nil
}

func (s *Service) invalidateActivation() {
	s.acache.invalidate()
	_ = s.writeActivationSnapshot(context.Background())
}

func (s *Service) snapshotPath() string {
	return filepath.Join(s.Cfg.DataDir, "activation", "snapshot.json")
}

type activationSnapshot struct {
	Version     int                     `json:"version"`
	GeneratedAt string                  `json:"generated_at,omitempty"`
	Edges       []domain.ActivationEdge `json:"edges"`
}

func (s *Service) activationWeightVersion(ctx context.Context) int {
	raw, ok, err := s.St.GetSetting(ctx, "activation_weight_version")
	if err != nil || !ok {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(raw))
	if n < 0 {
		return 0
	}
	return n
}

func (s *Service) writeActivationSnapshot(ctx context.Context) error {
	edges, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return err
	}
	version := s.activationWeightVersion(ctx) + 1
	b, err := json.Marshal(activationSnapshot{Version: version, GeneratedAt: domain.Now(), Edges: edges})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.snapshotPath()), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(s.snapshotPath(), b, 0o600); err != nil {
		return err
	}
	return s.St.SetSetting(ctx, "activation_weight_version", strconv.Itoa(version))
}

func (s *Service) loadActivationSnapshot() {
	b, err := os.ReadFile(s.snapshotPath())
	if err != nil {
		return
	}
	var snap activationSnapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		// Legacy unversioned snapshots are ignored: the DB is authoritative and will
		// be loaded on the first search.
		return
	}
	if snap.Version <= 0 || snap.Version < s.activationWeightVersion(context.Background()) {
		return
	}
	s.acache.set(buildActivationGraph(snap.Edges))
}
