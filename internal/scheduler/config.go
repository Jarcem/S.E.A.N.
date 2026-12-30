package scheduler

import (
	"context"
	"os"
	"strconv"
	"time"
)

// DefaultConfig returns the executor's documented defaults.
func DefaultConfig() Config {
	return Config{
		MaxAttempts:       5,
		BaseBackoff:       time.Second,
		MaxBackoff:        time.Minute,
		ScanInterval:      time.Second,
		StaleRunningAfter: 30 * time.Second,
	}
}

func (c Config) withDefaults() Config {
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 5
	}
	if c.BaseBackoff <= 0 {
		c.BaseBackoff = time.Second
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = time.Minute
	}
	if c.MaxBackoff < c.BaseBackoff {
		c.MaxBackoff = c.BaseBackoff
	}
	if c.ScanInterval <= 0 {
		c.ScanInterval = time.Second
	}
	if c.StaleRunningAfter <= 0 {
		c.StaleRunningAfter = 30 * time.Second
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.RunHistoryEnabled == nil {
		c.RunHistoryEnabled = func(context.Context) bool { return true }
	}
	return c
}

// delay returns the backoff applied after the failed attempt numbered attempt
// (1-based): BaseBackoff * 2^(attempt-1), capped at MaxBackoff.
func (c Config) delay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := c.BaseBackoff
	for i := 1; i < attempt; i++ {
		if d >= c.MaxBackoff {
			return c.MaxBackoff
		}
		d *= 2
		if d > c.MaxBackoff {
			return c.MaxBackoff
		}
	}
	return d
}

// ConfigFromEnv builds a Config from SEAN_SCHEDULER_* environment variables,
// falling back to DefaultConfig for unset or invalid values. It does not read
// the process-wide config package; wire it into config.Load if desired.
func ConfigFromEnv() Config {
	c := DefaultConfig()
	if v := os.Getenv("SEAN_SCHEDULER_MAX_ATTEMPTS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.MaxAttempts = n
		}
	}
	if v := os.Getenv("SEAN_SCHEDULER_BASE_BACKOFF"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.BaseBackoff = d
		}
	}
	if v := os.Getenv("SEAN_SCHEDULER_MAX_BACKOFF"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.MaxBackoff = d
		}
	}
	if v := os.Getenv("SEAN_SCHEDULER_SCAN_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.ScanInterval = d
		}
	}
	if v := os.Getenv("SEAN_SCHEDULER_STALE_RUNNING_AFTER"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.StaleRunningAfter = d
		}
	}
	return c
}
