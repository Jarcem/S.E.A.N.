package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func (s *Store) GetSetting(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.queryRow(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get setting %q: %w", key, err)
	}
	return v, true, nil
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.exec(ctx, "INSERT INTO settings(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at", key, value, domain.Now())
	return err
}

// ListSettingsByPrefix returns every stored setting whose key starts with
// prefix. The prefix is matched literally in Go after a LIKE prefilter, so SQL
// wildcard characters in the prefix cannot widen the result set.
func (s *Store) ListSettingsByPrefix(ctx context.Context, prefix string) (map[string]string, error) {
	rows, err := s.query(ctx, "SELECT key, value FROM settings WHERE key LIKE ? ORDER BY key", prefix+"%")
	if err != nil {
		return nil, fmt.Errorf("list settings by prefix %q: %w", prefix, err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		if strings.HasPrefix(key, prefix) {
			out[key] = value
		}
	}
	return out, rows.Err()
}

func (s *Store) CreateACL(ctx context.Context, name, description string) (domain.ACLPolicy, error) {
	p := domain.ACLPolicy{ID: domain.NewID("acl"), Name: name, Description: description, CreatedAt: domain.Now()}
	_, err := s.exec(ctx, "INSERT INTO acl_policy(id,name,description,created_at) VALUES(?,?,?,?)", p.ID, p.Name, p.Description, p.CreatedAt)
	if err != nil {
		return domain.ACLPolicy{}, fmt.Errorf("create acl: %w", err)
	}
	return p, nil
}

func (s *Store) GetACL(ctx context.Context, id string) (domain.ACLPolicy, error) {
	var p domain.ACLPolicy
	err := s.queryRow(ctx, "SELECT id,name,description,created_at FROM acl_policy WHERE id = ?", id).Scan(&p.ID, &p.Name, &p.Description, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

func (s *Store) ListACLs(ctx context.Context) ([]domain.ACLPolicy, error) {
	rows, err := s.query(ctx, "SELECT id,name,description,created_at FROM acl_policy ORDER BY created_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ACLPolicy{}
	for rows.Next() {
		var p domain.ACLPolicy
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) EnsureDefaultACL(ctx context.Context) (domain.ACLPolicy, error) {
	rows, err := s.query(ctx, "SELECT id,name,description,created_at FROM acl_policy ORDER BY created_at, id")
	if err != nil {
		return domain.ACLPolicy{}, err
	}
	defer rows.Close()
	if rows.Next() {
		var p domain.ACLPolicy
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.CreatedAt); err != nil {
			return p, err
		}
		return p, nil
	}
	if err := rows.Err(); err != nil {
		return domain.ACLPolicy{}, err
	}
	rows.Close()
	return s.CreateACL(ctx, "default", "default ACL policy")
}

const apiKeyCols = "id,key_hash,name,owner,role,acl_policy_id,status,scopes,created_at,expires_at,last_used_at"

type rowScanner interface{ Scan(...any) error }

func scanAPIKey(sc rowScanner) (domain.APIKey, error) {
	var k domain.APIKey
	var scopes string
	var exp, last sql.NullString
	if err := sc.Scan(&k.ID, &k.KeyHash, &k.Name, &k.Owner, &k.Role, &k.ACLPolicyID, &k.Status, &scopes, &k.CreatedAt, &exp, &last); err != nil {
		return k, err
	}
	if err := json.Unmarshal([]byte(scopes), &k.Scopes); err != nil {
		return k, fmt.Errorf("decode api key scopes: %w", err)
	}
	k.ExpiresAt, k.LastUsedAt = nullStr(exp), nullStr(last)
	return k, nil
}

func (s *Store) InsertAPIKey(ctx context.Context, k domain.APIKey) error {
	scopes, _ := json.Marshal(k.Scopes)
	_, err := s.exec(ctx, "INSERT INTO api_key("+apiKeyCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?)", k.ID, k.KeyHash, k.Name, k.Owner, k.Role, k.ACLPolicyID, k.Status, string(scopes), k.CreatedAt, k.ExpiresAt, k.LastUsedAt)
	return err
}

func (s *Store) FindAPIKeysByFingerprint(ctx context.Context, fp string) ([]domain.APIKey, error) {
	rows, err := s.query(ctx, "SELECT "+apiKeyCols+" FROM api_key WHERE key_hash LIKE ?", fp+":%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) GetAPIKey(ctx context.Context, id string) (domain.APIKey, error) {
	k, err := scanAPIKey(s.queryRow(ctx, "SELECT "+apiKeyCols+" FROM api_key WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	return k, err
}

func (s *Store) ListAPIKeys(ctx context.Context) ([]domain.APIKey, error) {
	rows, err := s.query(ctx, "SELECT "+apiKeyCols+" FROM api_key ORDER BY created_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.APIKey{}
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) RevokeAPIKey(ctx context.Context, id string) (bool, error) {
	res, err := s.exec(ctx, "UPDATE api_key SET status = 'revoked' WHERE id = ? AND status <> 'revoked'", id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) TouchAPIKey(ctx context.Context, id string) error {
	_, err := s.exec(ctx, "UPDATE api_key SET last_used_at = ? WHERE id = ?", domain.Now(), id)
	return err
}

func (s *Store) UpdateAPIKeyRole(ctx context.Context, id, role, aclID string) (bool, error) {
	res, err := s.exec(ctx, "UPDATE api_key SET role = ?, acl_policy_id = ? WHERE id = ?", role, aclID, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) CountAPIKeys(ctx context.Context) (int, error) {
	var n int
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM api_key").Scan(&n)
	return n, err
}
