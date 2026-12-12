package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

const (
	Port = ":9999"
	Path = "/health"
)

// CheckURL is the URL Check probes for a server listening on addr (such as Port).
func CheckURL(addr string) string { return "http://127.0.0.1" + addr + Path }

type Server struct {
	httpServer *http.Server
	logger     *slog.Logger
	version    string
	isHealthy  *atomic.Bool
}

// NewServer returns a health server for addr (such as Port) reporting isHealthy.
func NewServer(addr string, logger *slog.Logger, version string, isHealthy *atomic.Bool) *Server {
	mux := http.NewServeMux()

	mux.HandleFunc(Path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		// Check the atomic flag
		healthy := isHealthy.Load()

		statusStr := "healthy"
		statusCode := http.StatusOK

		if !healthy {
			statusStr = "unhealthy"
			statusCode = http.StatusServiceUnavailable // 503 Error
		}

		w.WriteHeader(statusCode)

		if err := json.NewEncoder(w).Encode(map[string]string{
			"status":  statusStr,
			"service": "traefik-mesh-companion",
			"version": version,
		}); err != nil {
			logger.Error("Failed to encode health response", slog.Any("error", err))
		}
	})

	return &Server{
		httpServer: &http.Server{
			Addr:              addr,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
		},
		logger:    logger,
		version:   version,
		isHealthy: isHealthy,
	}
}

// Start boots the server. It blocks until stopped.
func (s *Server) Start() error {
	s.logger.Debug("Starting background health server", "addr", s.httpServer.Addr, "version", s.version)
	if err := s.httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Stop gracefully shuts down the health server
func (s *Server) Stop(ctx context.Context) error {
	s.logger.Debug("Shutting down background health server")
	return s.httpServer.Shutdown(ctx)
}

// Check performs the HTTP GET used by the -health flag (Docker healthcheck, readiness probe).
// It returns an error if the ping fails, times out or the server reports unhealthy.
func Check(url string) error {
	// A strict 2-second timeout prevents the healthcheck from hanging
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}

	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("healthcheck failed to connect: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck returned unexpected status: %d", resp.StatusCode)
	}

	return nil
}
