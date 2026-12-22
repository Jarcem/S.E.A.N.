package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// ModelConfig is the persisted runtime configuration for the optional model
// providers. It is stored in the settings table so values edited in the Web
// console survive restarts; environment variables seed the first copy.
type ModelConfig struct {
	EmbeddingAPIBase string `json:"embedding_api_base"`
	EmbeddingAPIKey  string `json:"embedding_api_key,omitempty"`
	EmbeddingModel   string `json:"embedding_model"`
	EmbeddingDim     int    `json:"embedding_dim"`
	LLMAPIBase       string `json:"llm_api_base"`
	LLMAPIKey        string `json:"llm_api_key,omitempty"`
	LLMModel         string `json:"llm_model"`
}

// ModelConfigFromEnv picks the model-provider fields out of the loaded Config.
func (c Config) ModelConfig() ModelConfig {
	return ModelConfig{
		EmbeddingAPIBase: c.EmbeddingAPIURL,
		EmbeddingAPIKey:  c.EmbeddingAPIKey,
		EmbeddingModel:   c.EmbeddingModel,
		EmbeddingDim:     c.EmbeddingDim,
		LLMAPIBase:       c.LLMAPIURL,
		LLMAPIKey:        c.LLMAPIKey,
		LLMModel:         c.LLMModel,
	}
}

// ApplyModelConfig writes model-provider fields back onto a Config.
func (c *Config) ApplyModelConfig(m ModelConfig) {
	c.EmbeddingAPIURL = m.EmbeddingAPIBase
	c.EmbeddingAPIKey = m.EmbeddingAPIKey
	c.EmbeddingModel = m.EmbeddingModel
	c.EmbeddingDim = m.EmbeddingDim
	c.LLMAPIURL = m.LLMAPIBase
	c.LLMAPIKey = m.LLMAPIKey
	c.LLMModel = m.LLMModel
}

func (m ModelConfig) JSON() string {
	b, _ := json.Marshal(m)
	return string(b)
}

func (m ModelConfig) Validate() error {
	if m.EmbeddingDim < 8 || m.EmbeddingDim > 4096 {
		return fmt.Errorf("embedding_dim must be in [8,4096]")
	}
	if err := validateProviderURL("embedding_api_base", m.EmbeddingAPIBase); err != nil {
		return err
	}
	if err := validateProviderURL("llm_api_base", m.LLMAPIBase); err != nil {
		return err
	}
	if strings.TrimSpace(m.EmbeddingAPIBase) != "" && strings.TrimSpace(m.EmbeddingModel) == "" {
		return fmt.Errorf("embedding_model is required when embedding_api_base is set")
	}
	if strings.TrimSpace(m.LLMAPIBase) != "" && strings.TrimSpace(m.LLMModel) == "" {
		return fmt.Errorf("llm_model is required when llm_api_base is set")
	}
	return nil
}

func validateProviderURL(name, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%s must be an http(s) URL", name)
	}
	return nil
}

func ParseModelConfig(raw string) (ModelConfig, error) {
	var m ModelConfig
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return m, fmt.Errorf("parse model config: %w", err)
	}
	m.EmbeddingAPIBase = strings.TrimRight(strings.TrimSpace(m.EmbeddingAPIBase), "/")
	m.LLMAPIBase = strings.TrimRight(strings.TrimSpace(m.LLMAPIBase), "/")
	m.EmbeddingModel = strings.TrimSpace(m.EmbeddingModel)
	m.LLMModel = strings.TrimSpace(m.LLMModel)
	if err := m.Validate(); err != nil {
		return m, err
	}
	return m, nil
}
