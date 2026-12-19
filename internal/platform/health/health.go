package health

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vrundupadhyay/payments/internal/platform/httpx"
)

const defaultDrainDelay = 5 * time.Second

// Manager tracks process drain state so /readyz flips to 503 during SIGTERM shutdown
// while /healthz continues returning 200 OK.
type Manager struct {
	draining   atomic.Bool
	drainDelay time.Duration
}

// NewManager creates a Manager configured from DRAIN_DELAY (default 5s).
func NewManager(drainDelay time.Duration) *Manager {
	if drainDelay < 0 {
		drainDelay = 0
	}
	return &Manager{drainDelay: drainDelay}
}

// DrainDelayFromEnv reads DRAIN_DELAY (e.g. "5s", "0s"), falling back to 5s.
func DrainDelayFromEnv() time.Duration {
	raw := strings.TrimSpace(os.Getenv("DRAIN_DELAY"))
	if raw == "" {
		return defaultDrainDelay
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return defaultDrainDelay
	}
	return d
}

// StartDrain marks the service unready (/readyz returns 503).
func (m *Manager) StartDrain() {
	m.draining.Store(true)
}

// IsDraining reports whether the process has entered graceful drain.
func (m *Manager) IsDraining() bool {
	return m.draining.Load()
}

// DrainDelay returns the configured drain window before stopping listeners.
func (m *Manager) DrainDelay() time.Duration {
	return m.drainDelay
}

// HealthzHandler handles liveness checks purely in-process (never checks external DBs).
func (m *Manager) HealthzHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

// ReadyzHandler handles readiness checks: 503 when draining or when pingFn fails.
func (m *Manager) ReadyzHandler(pingFn func(context.Context) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if m.draining.Load() {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "draining"})
			return
		}
		if pingFn != nil {
			if err := pingFn(r.Context()); err != nil {
				httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready"})
				return
			}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}
}

// WaitDrain flips readiness to 503 and sleeps for drainDelay before stopping servers.
func (m *Manager) WaitDrain() {
	m.StartDrain()
	if m.drainDelay > 0 {
		time.Sleep(m.drainDelay)
	}
}

// RunCheck probes local /readyz with a 2s timeout for distroless container HEALTHCHECK.
func RunCheck(addr string) error {
	target := strings.TrimSpace(addr)
	if target == "" {
		return fmt.Errorf("healthcheck addr required")
	}
	if strings.HasPrefix(target, ":") {
		target = "127.0.0.1" + target
	}
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		target = "http://" + target
	}
	target = strings.TrimRight(target, "/") + "/readyz"

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy status %d from %s", resp.StatusCode, target)
	}
	return nil
}
