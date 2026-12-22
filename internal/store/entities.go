package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var ErrNotFound = errors.New("not found")

// ---------------------------------------------------------------- domains

type Domain struct {
	ID             int64
	Name           string
	DKIMSelector   string
	DKIMPrivateKey string
	Active         bool
	CreatedAt      time.Time
}

func scanDomain(sc interface{ Scan(...any) error }) (*Domain, error) {
	var d Domain
	var active int
	var created int64
	if err := sc.Scan(&d.ID, &d.Name, &d.DKIMSelector, &d.DKIMPrivateKey, &active, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	d.Active = active == 1
	d.CreatedAt = time.Unix(created, 0)
	return &d, nil
}

const domainCols = `id, name, dkim_selector, dkim_private_key, active, created_at`

func (s *Store) CreateDomain(ctx context.Context, name, selector, privPEM string) (*Domain, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO domains (name, dkim_selector, dkim_private_key, active, created_at) VALUES (?,?,?,1,?)`,
		name, selector, privPEM, now())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.GetDomain(ctx, id)
}

func (s *Store) GetDomain(ctx context.Context, id int64) (*Domain, error) {
	return scanDomain(s.db.QueryRowContext(ctx, `SELECT `+domainCols+` FROM domains WHERE id = ?`, id))
}

func (s *Store) GetDomainByName(ctx context.Context, name string) (*Domain, error) {
	return scanDomain(s.db.QueryRowContext(ctx, `SELECT `+domainCols+` FROM domains WHERE name = ?`, strings.ToLower(name)))
}

func (s *Store) ListDomains(ctx context.Context) ([]*Domain, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+domainCols+` FROM domains ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Domain
	for rows.Next() {
		d, err := scanDomain(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) SetDomainActive(ctx context.Context, id int64, active bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE domains SET active = ? WHERE id = ?`, b2i(active), id)
	return err
}

func (s *Store) UpdateDomainDKIM(ctx context.Context, id int64, selector, privPEM string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE domains SET dkim_selector = ?, dkim_private_key = ? WHERE id = ?`, selector, privPEM, id)
	return err
}

func (s *Store) DeleteDomain(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM domains WHERE id = ?`, id)
	return err
}

// ---------------------------------------------------------------- API keys

type APIKey struct {
	ID            int64
	Name          string
	Kind          string // "server" or "browser"
	Prefix        string
	Domains       []string // allowed sender domains; empty = every configured domain
	Recipients    []string // allowed recipients (addresses or @domain); empty = anyone
	Origins       []string // allowed browser origins for the HTTP API; empty = no browser calls
	IPs           []string // allowed client IPs/CIDRs; empty = any
	RatePerMinute int      // 0 = global default
	RatePerHour   int      // 0 = global default
	AllowSMTP     bool
	AllowAPI      bool
	Active        bool
	CreatedAt     time.Time
	LastUsedAt    time.Time
}

const keyCols = `id, name, kind, prefix, domains, recipients, origins, ips, rate_per_minute, rate_per_hour, allow_smtp, allow_api, active, created_at, last_used_at`

func scanKey(sc interface{ Scan(...any) error }) (*APIKey, error) {
	var k APIKey
	var domains, rcpts, origins, ips string
	var smtp, api, active int
	var created, used int64
	if err := sc.Scan(&k.ID, &k.Name, &k.Kind, &k.Prefix, &domains, &rcpts, &origins, &ips, &k.RatePerMinute, &k.RatePerHour,
		&smtp, &api, &active, &created, &used); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	k.Domains, k.Recipients, k.Origins, k.IPs = SplitList(domains), SplitList(rcpts), SplitList(origins), SplitList(ips)
	k.AllowSMTP, k.AllowAPI, k.Active = smtp == 1, api == 1, active == 1
	k.CreatedAt = time.Unix(created, 0)
	if used > 0 {
		k.LastUsedAt = time.Unix(used, 0)
	}
	return &k, nil
}

func (s *Store) CreateAPIKey(ctx context.Context, k *APIKey, hash string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO api_keys
		(name, kind, prefix, key_hash, domains, recipients, origins, ips, rate_per_minute, rate_per_hour, allow_smtp, allow_api, active, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,1,?)`,
		k.Name, k.Kind, k.Prefix, hash, JoinList(k.Domains), JoinList(k.Recipients), JoinList(k.Origins), JoinList(k.IPs),
		k.RatePerMinute, k.RatePerHour, b2i(k.AllowSMTP), b2i(k.AllowAPI), now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateAPIKey(ctx context.Context, k *APIKey) error {
	_, err := s.db.ExecContext(ctx, `UPDATE api_keys SET name=?, kind=?, domains=?, recipients=?, origins=?, ips=?,
		rate_per_minute=?, rate_per_hour=?, allow_smtp=?, allow_api=?, active=? WHERE id=?`,
		k.Name, k.Kind, JoinList(k.Domains), JoinList(k.Recipients), JoinList(k.Origins), JoinList(k.IPs),
		k.RatePerMinute, k.RatePerHour, b2i(k.AllowSMTP), b2i(k.AllowAPI), b2i(k.Active), k.ID)
	return err
}

func (s *Store) GetAPIKey(ctx context.Context, id int64) (*APIKey, error) {
	return scanKey(s.db.QueryRowContext(ctx, `SELECT `+keyCols+` FROM api_keys WHERE id = ?`, id))
}

func (s *Store) GetAPIKeyByHash(ctx context.Context, hash string) (*APIKey, error) {
	return scanKey(s.db.QueryRowContext(ctx, `SELECT `+keyCols+` FROM api_keys WHERE key_hash = ?`, hash))
}

func (s *Store) ListAPIKeys(ctx context.Context) ([]*APIKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+keyCols+` FROM api_keys ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*APIKey
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) TouchAPIKey(ctx context.Context, id int64) {
	_, _ = s.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, now(), id)
}

func (s *Store) DeleteAPIKey(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
	return err
}

// ---------------------------------------------------------------- IP blocks

type IPBlock struct {
	ID        int64
	CIDR      string
	Note      string
	CreatedAt time.Time
	ExpiresAt time.Time // zero = permanent
}

func (s *Store) AddIPBlock(ctx context.Context, cidr, note string, expires time.Time) error {
	var exp int64
	if !expires.IsZero() {
		exp = expires.Unix()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO ip_blocks (cidr, note, created_at, expires_at) VALUES (?,?,?,?)
		ON CONFLICT(cidr) DO UPDATE SET note=excluded.note, expires_at=excluded.expires_at`, cidr, note, now(), exp)
	return err
}

func (s *Store) ListIPBlocks(ctx context.Context) ([]*IPBlock, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, cidr, note, created_at, expires_at FROM ip_blocks
		WHERE expires_at = 0 OR expires_at > ? ORDER BY created_at DESC`, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*IPBlock
	for rows.Next() {
		var b IPBlock
		var c, e int64
		if err := rows.Scan(&b.ID, &b.CIDR, &b.Note, &c, &e); err != nil {
			return nil, err
		}
		b.CreatedAt = time.Unix(c, 0)
		if e > 0 {
			b.ExpiresAt = time.Unix(e, 0)
		}
		out = append(out, &b)
	}
	return out, rows.Err()
}

func (s *Store) DeleteIPBlock(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ip_blocks WHERE id = ?`, id)
	return err
}

// ---------------------------------------------------------------- suppressions

type Suppression struct {
	Email     string
	Reason    string
	CreatedAt time.Time
}

func (s *Store) AddSuppression(ctx context.Context, email, reason string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO suppressions (email, reason, created_at) VALUES (?,?,?)
		ON CONFLICT(email) DO UPDATE SET reason=excluded.reason`, strings.ToLower(email), reason, now())
	return err
}

func (s *Store) IsSuppressed(ctx context.Context, email string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM suppressions WHERE email = ?`, strings.ToLower(email)).Scan(&n)
	return n > 0, err
}

func (s *Store) ListSuppressions(ctx context.Context) ([]*Suppression, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT email, reason, created_at FROM suppressions ORDER BY created_at DESC LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Suppression
	for rows.Next() {
		var x Suppression
		var c int64
		if err := rows.Scan(&x.Email, &x.Reason, &c); err != nil {
			return nil, err
		}
		x.CreatedAt = time.Unix(c, 0)
		out = append(out, &x)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSuppression(ctx context.Context, email string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM suppressions WHERE email = ?`, strings.ToLower(email))
	return err
}

// ---------------------------------------------------------------- helpers

// SplitList parses a newline/comma separated list into trimmed, lower-cased,
// de-duplicated entries.
func SplitList(s string) []string {
	f := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ' ' || r == '\t' })
	seen := map[string]bool{}
	var out []string
	for _, v := range f {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func JoinList(l []string) string { return strings.Join(l, "\n") }
