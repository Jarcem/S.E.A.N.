package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/store"
)

const modelConfigKey = "model_config"

// ApplyStoredModelConfig loads an administrator-saved model configuration from
// the settings table and overlays it on the environment-derived config. It must
// run before the Python worker starts because the worker needs the effective
// embedding dimension. A missing setting is seeded from the environment.
func ApplyStoredModelConfig(ctx context.Context, st *store.Store, cfg config.Config) (config.Config, error) {
	raw, ok, err := st.GetSetting(ctx, modelConfigKey)
	if err != nil {
		return cfg, err
	}
	if !ok {
		if err := st.SetSetting(ctx, modelConfigKey, cfg.ModelConfig().JSON()); err != nil {
			return cfg, err
		}
		return cfg, nil
	}
	m, err := config.ParseModelConfig(raw)
	if err != nil {
		return cfg, fmt.Errorf("load %s: %w", modelConfigKey, err)
	}
	cfg.ApplyModelConfig(m)
	return cfg, nil
}

// SavedModelConfig returns the model configuration currently persisted for the
// next start. It falls back to the active process config before the first save.
func (s *Service) SavedModelConfig(ctx context.Context) (config.ModelConfig, error) {
	raw, ok, err := s.St.GetSetting(ctx, modelConfigKey)
	if err != nil {
		return config.ModelConfig{}, err
	}
	if !ok {
		return s.Cfg.ModelConfig(), nil
	}
	return config.ParseModelConfig(raw)
}

// ActiveModelConfig returns the configuration the running process actually
// loaded at startup.
func (s *Service) ActiveModelConfig() config.ModelConfig { return s.Cfg.ModelConfig() }

// SetModelConfig persists a new model-provider configuration. Embedding
// changes require a restart (and an index rebuild when model or dimension
// changes); the response state tells the caller whether a restart is pending.
func (s *Service) SetModelConfig(ctx context.Context, m config.ModelConfig, actor string) error {
	m.EmbeddingAPIBase = strings.TrimRight(strings.TrimSpace(m.EmbeddingAPIBase), "/")
	m.LLMAPIBase = strings.TrimRight(strings.TrimSpace(m.LLMAPIBase), "/")
	m.EmbeddingModel = strings.TrimSpace(m.EmbeddingModel)
	m.LLMModel = strings.TrimSpace(m.LLMModel)
	m.EmbeddingAPIKey = strings.TrimSpace(m.EmbeddingAPIKey)
	m.LLMAPIKey = strings.TrimSpace(m.LLMAPIKey)
	if err := m.Validate(); err != nil {
		return err
	}
	if err := s.St.SetSetting(ctx, modelConfigKey, m.JSON()); err != nil {
		return err
	}
	// Changing the embedding model or dimension invalidates the derived index:
	// mark the rebuild state now (before the host self-restart) so the next
	// start keeps rebuild_required until `sean maintenance index rebuild
	// --reembed` has rebuilt the vectors and the baseline index. LLM/key/base
	// only changes leave the embedding state untouched.
	active := s.ActiveModelConfig()
	if m.EmbeddingModel != active.EmbeddingModel || m.EmbeddingDim != active.EmbeddingDim {
		if err := s.markEmbeddingRebuildRequired(ctx, actor, m.EmbeddingModel, m.EmbeddingDim); err != nil {
			return err
		}
	}
	return s.audit(ctx, actor, "config_change", "model_config", "", "", "allow",
		fmt.Sprintf("embedding_base=%s embedding_model=%s embedding_dim=%d llm_base=%s llm_model=%s",
			m.EmbeddingAPIBase, m.EmbeddingModel, m.EmbeddingDim, m.LLMAPIBase, m.LLMModel))
}
