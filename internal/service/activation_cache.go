package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/Jarcem/S.E.A.N/internal/activation"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// activationCache is the hot in-memory layer of the three-layer SNN weight
// store. The durable DB layer remains the source of truth; a snapshot file is
// the cold layer used to warm the cache and recover quickly after restart.
type activationCache struct {
	mu    sync.Mutex
	graph activation.Graph
	ready bool
}

func (c *activationCache) get() (activation.Graph, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.graph, c.ready
}

func (c *activationCache) set(g activation.Graph) {
	c.mu.Lock()
	c.graph = g
	c.ready = true
	c.mu.Unlock()
}

func (c *activationCache) invalidate() {
	c.mu.Lock()
	c.ready = false
	c.mu.Unlock()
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

func (s *Service) writeActivationSnapshot(ctx context.Context) error {
	edges, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return err
	}
	b, err := json.Marshal(edges)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.snapshotPath()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.snapshotPath(), b, 0o600)
}

func (s *Service) loadActivationSnapshot() {
	b, err := os.ReadFile(s.snapshotPath())
	if err != nil {
		return
	}
	var edges []domain.ActivationEdge
	if err := json.Unmarshal(b, &edges); err != nil {
		return
	}
	s.acache.set(buildActivationGraph(edges))
}
