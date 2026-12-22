// Package worker manages the Docling/LanceDB Python sidecar lifecycle.
package worker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	PythonCommand string
	PythonPath    string
	Addr          string
	DataDir       string
	CacheDir      string
	LanceDBPath   string
	EmbeddingDim  int
	Mode          string // "embedded" starts the child process; "external" only health-checks.
}

type Process struct {
	cfg    Config
	cmd    *exec.Cmd
	client *http.Client
}

func (c Config) baseURL() string {
	a := c.Addr
	if !strings.Contains(a, "://") {
		a = "http://" + a
	}
	return strings.TrimRight(a, "/")
}

// Start launches the worker (embedded mode) or prepares an external health
// check (external mode). Call WaitReady before use.
func Start(cfg Config) (*Process, error) {
	if cfg.Mode == "" {
		cfg.Mode = "embedded"
	}
	if cfg.EmbeddingDim <= 0 {
		cfg.EmbeddingDim = 64
	}
	p := &Process{cfg: cfg, client: &http.Client{Timeout: 2 * time.Second}}
	if cfg.Mode == "external" {
		return p, nil
	}
	python := cfg.PythonCommand
	if strings.TrimSpace(python) == "" {
		python = "python"
	}
	cmd := exec.Command(python, "-m", "sean_worker")
	env := os.Environ()
	env = append(env,
		"PYTHONPATH="+cfg.PythonPath,
		"SEAN_DATA_DIR="+cfg.DataDir,
		"SEAN_WORKER_ADDR="+cfg.Addr,
		"EMBEDDING_DIM="+strconv.Itoa(cfg.EmbeddingDim),
	)
	if strings.TrimSpace(cfg.LanceDBPath) != "" {
		env = append(env, "LANCEDB_PATH="+cfg.LanceDBPath)
	}
	if cfg.CacheDir != "" {
		env = append(env,
			"HF_HOME="+filepath.Join(cfg.CacheDir, "huggingface"),
			"HF_HUB_CACHE="+filepath.Join(cfg.CacheDir, "huggingface", "hub"),
			"TRANSFORMERS_CACHE="+filepath.Join(cfg.CacheDir, "huggingface", "transformers"),
			"TORCH_HOME="+filepath.Join(cfg.CacheDir, "torch"),
			"PIP_CACHE_DIR="+filepath.Join(cfg.CacheDir, "pip"),
			"UV_CACHE_DIR="+filepath.Join(cfg.CacheDir, "uv"),
		)
	}
	cmd.Env = env
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start worker: %w", err)
	}
	p.cmd = cmd
	return p, nil
}

// WaitReady blocks until the worker answers /health or the timeout elapses.
func (p *Process) WaitReady(ctx context.Context) error {
	deadline := time.Now().Add(90 * time.Second)
	for {
		if p.healthy(ctx) {
			return nil
		}
		if time.Now().After(deadline) {
			if p.cmd != nil {
				_ = p.Stop()
			}
			return errors.New("worker did not become ready within 90s")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (p *Process) healthy(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.baseURL()+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (p *Process) Stop() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	_ = p.cmd.Process.Signal(os.Interrupt)
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case <-done:
		return nil
	case <-time.After(5 * time.Second):
		_ = p.cmd.Process.Kill()
		<-done
		return nil
	}
}
