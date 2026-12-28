package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/config"
)

func modelKeyHint(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	r := []rune(key)
	if len(r) <= 4 {
		return "••••"
	}
	return "••••" + string(r[len(r)-4:])
}

func (s *Server) modelConfigView(ctx context.Context) (map[string]any, error) {
	saved, err := s.Svc.SavedModelConfig(ctx)
	if err != nil {
		return nil, err
	}
	active := s.Svc.ActiveModelConfig()
	embeddingProvider := "hash-fallback"
	if strings.TrimSpace(active.EmbeddingAPIBase) != "" {
		embeddingProvider = "openai-compatible"
	}
	llmProvider := "deterministic"
	if strings.TrimSpace(active.LLMAPIBase) != "" {
		llmProvider = "openai-compatible"
	}
	restartRequired := saved != active
	return map[string]any{
		"embedding_api_base":     saved.EmbeddingAPIBase,
		"embedding_api_key_set":  saved.EmbeddingAPIKey != "",
		"embedding_api_key_hint": modelKeyHint(saved.EmbeddingAPIKey),
		"embedding_model":        saved.EmbeddingModel,
		"embedding_dim":          saved.EmbeddingDim,
		"llm_api_base":           saved.LLMAPIBase,
		"llm_api_key_set":        saved.LLMAPIKey != "",
		"llm_api_key_hint":       modelKeyHint(saved.LLMAPIKey),
		"llm_model":              saved.LLMModel,
		"restart_required":       restartRequired,
		"active": map[string]any{
			"embedding_provider": embeddingProvider,
			"embedding_api_base": active.EmbeddingAPIBase,
			"embedding_model":    active.EmbeddingModel,
			"embedding_dim":      active.EmbeddingDim,
			"llm_provider":       llmProvider,
			"llm_api_base":       active.LLMAPIBase,
			"llm_model":          active.LLMModel,
		},
	}, nil
}

func (s *Server) handleGetModelConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	view, err := s.modelConfigView(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type modelConfigUpdate struct {
	EmbeddingAPIBase     *string `json:"embedding_api_base"`
	EmbeddingAPIKey      *string `json:"embedding_api_key"`
	ClearEmbeddingAPIKey bool    `json:"clear_embedding_api_key"`
	EmbeddingModel       *string `json:"embedding_model"`
	EmbeddingDim         *int    `json:"embedding_dim"`
	LLMAPIBase           *string `json:"llm_api_base"`
	LLMAPIKey            *string `json:"llm_api_key"`
	ClearLLMAPIKey       bool    `json:"clear_llm_api_key"`
	LLMModel             *string `json:"llm_model"`
}

func strOr(p *string, fallback string) string {
	if p == nil {
		return fallback
	}
	return *p
}

func (s *Server) handleSetModelConfig(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in modelConfigUpdate
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.Svc.SavedModelConfig(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	m := config.ModelConfig{
		EmbeddingAPIBase: strOr(in.EmbeddingAPIBase, saved.EmbeddingAPIBase),
		EmbeddingAPIKey:  saved.EmbeddingAPIKey,
		EmbeddingModel:   strOr(in.EmbeddingModel, saved.EmbeddingModel),
		EmbeddingDim:     saved.EmbeddingDim,
		LLMAPIBase:       strOr(in.LLMAPIBase, saved.LLMAPIBase),
		LLMAPIKey:        saved.LLMAPIKey,
		LLMModel:         strOr(in.LLMModel, saved.LLMModel),
	}
	if in.EmbeddingDim != nil {
		m.EmbeddingDim = *in.EmbeddingDim
	}
	if in.EmbeddingAPIKey != nil && strings.TrimSpace(*in.EmbeddingAPIKey) != "" {
		m.EmbeddingAPIKey = strings.TrimSpace(*in.EmbeddingAPIKey)
	}
	if in.ClearEmbeddingAPIKey {
		m.EmbeddingAPIKey = ""
	}
	if in.LLMAPIKey != nil && strings.TrimSpace(*in.LLMAPIKey) != "" {
		m.LLMAPIKey = strings.TrimSpace(*in.LLMAPIKey)
	}
	if in.ClearLLMAPIKey {
		m.LLMAPIKey = ""
	}
	if err := s.Svc.SetModelConfig(r.Context(), m, p.Subject()); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	view, err := s.modelConfigView(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	// A persisted change that differs from the active process config can only
	// take effect in a new process; ask the host to self-restart after this
	// response is written.
	autoRestart := view["restart_required"] == true && s.RestartFunc != nil
	if autoRestart {
		view["auto_restart"] = true
	}
	writeJSON(w, http.StatusOK, view)
	if autoRestart {
		s.RestartFunc("model_config")
	}
}
