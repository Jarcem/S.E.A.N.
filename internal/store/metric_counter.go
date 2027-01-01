package store

import (
	"context"
	"fmt"
)

// LoadMetricCounters returns the persisted monitor cumulative counters. Missing
// rows are simply absent from the map; callers treat them as zero.
func (s *Store) LoadMetricCounters(ctx context.Context) (map[string]int64, error) {
	rows, err := s.query(ctx, "SELECT name, value FROM metric_counter")
	if err != nil {
		return nil, fmt.Errorf("load metric counters: %w", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var name string
		var value int64
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		out[name] = value
	}
	return out, rows.Err()
}

// SetMetricCounter persists the absolute value of one monitor counter. The
// in-memory counter is authoritative; this absolute upsert lets a retry repair
// a failed or reordered write without double counting.
func (s *Store) SetMetricCounter(ctx context.Context, name string, value int64, updatedAt string) error {
	_, err := s.exec(ctx, "INSERT INTO metric_counter(name,value,updated_at) VALUES(?,?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at", name, value, updatedAt)
	if err != nil {
		return fmt.Errorf("set metric counter %q: %w", name, err)
	}
	return nil
}

// ResetMetricCounters atomically zeroes the given monitor counters and records
// the reset timestamp in settings. It never touches business tables, audit or
// the quality-gate circuit state.
func (s *Store) ResetMetricCounters(ctx context.Context, names []string, resetAt string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, name := range names {
		if _, err := tx.ExecContext(ctx, s.q("INSERT INTO metric_counter(name,value,updated_at) VALUES(?,0,?) ON CONFLICT(name) DO UPDATE SET value=0, updated_at=excluded.updated_at"), name, resetAt); err != nil {
			return fmt.Errorf("reset metric counter %q: %w", name, err)
		}
	}
	if _, err := tx.ExecContext(ctx, s.q("INSERT INTO settings(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at"), "monitor_counters_reset_at", resetAt, resetAt); err != nil {
		return fmt.Errorf("record monitor counter reset: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit metric counter reset: %w", err)
	}
	return nil
}
