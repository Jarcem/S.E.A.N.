// Command sean runs the SEAN shared-memory server (HTTP + MCP) or an MCP stdio bridge.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Jarcem/S.E.A.N/internal/api"
	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/service"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

const version = "0.1.0"

func main() {
	if err := run(); err != nil {
		log.Fatalf("sean: %v", err)
	}
}

func run() error {
	stdio := flag.Bool("stdio", false, "run as an MCP stdio server (requires SEAN_API_KEY)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("sean", version)
		return nil
	}

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	svc, err := service.New(ctx, st, cfg)
	if err != nil {
		return err
	}
	srv, err := api.New(ctx, svc, st, cfg)
	if err != nil {
		return err
	}

	if *stdio {
		raw := os.Getenv("SEAN_API_KEY")
		if raw == "" {
			return errors.New("SEAN_API_KEY is required with -stdio")
		}
		p, err := srv.AuthenticateRawKey(ctx, raw)
		if err != nil {
			return fmt.Errorf("stdio authentication: %w", err)
		}
		mcpServer := srv.NewMCPServer(p)
		log.Printf("sean %s MCP stdio ready", version)
		if err := mcpServer.Run(ctx, &mcp.StdioTransport{}); err != nil {
			return fmt.Errorf("mcp stdio: %w", err)
		}
		return nil
	}

	h := &http.Server{Addr: cfg.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("sean %s listening on %s (db=%s search=%s)", version, cfg.Addr, st.Backend, cfg.SearchBackend)
		errCh <- h.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = h.Shutdown(shutdownCtx)
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
