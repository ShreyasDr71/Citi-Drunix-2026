// Package state is the API's read model: SQL over each organisation's own
// Drunix world state in YugabyteDB, read-only.
//
// Drunix keeps a chaincode namespace in the table <channel>.<chaincode>
// with one row per key: the key ("d" + namespace + NUL + key, as bytes), the
// committed JSON value, and the block and transaction that wrote it.
// Private collections live in <channel>."<chaincode>$$p<collection>" on
// member orgs only, and as hashes in "...$$h<collection>" on every org.
//
// Every list comes from the viewing org's own database, so the API only
// ever shows committed data (T4), and "view as BankB" really reads BankB's
// copy (D6). The chaincode never reads this database; it reads state
// through its peer.
package state

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"capitaljaal/chaincode/model"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB holds one read-only pool per organisation.
type DB struct {
	ns    string // chaincode namespace, e.g. "jaal"
	table string // "jaal"."jaal"
	pools map[string]*pgxpool.Pool
}

var ident = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Open connects to each org's database. dsns maps MSP ID to DSN.
func Open(ctx context.Context, channel, chaincode string, dsns map[string]string) (*DB, error) {
	if !ident.MatchString(channel) || !ident.MatchString(chaincode) {
		return nil, errors.New("channel and chaincode must be lowercase identifiers")
	}
	d := &DB{ns: chaincode, table: fmt.Sprintf(`%q.%q`, channel, chaincode), pools: map[string]*pgxpool.Pool{}}
	for msp, dsn := range dsns {
		cfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", msp, err)
		}
		cfg.MaxConns = 6
		cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
		p, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", msp, err)
		}
		d.pools[msp] = p
	}
	return d, nil
}

// Close closes every pool.
func (d *DB) Close() {
	for _, p := range d.pools {
		p.Close()
	}
}

func (d *DB) pool(msp string) (*pgxpool.Pool, error) {
	p, ok := d.pools[msp]
	if !ok {
		return nil, fmt.Errorf("no state database for %s", msp)
	}
	return p, nil
}

func (d *DB) rowKey(key string) []byte { return []byte("d" + d.ns + "\x00" + key) }

// Row is one committed value with the block that wrote it.
type Row struct {
	Block uint64          `json:"block"`
	TxNum uint64          `json:"txNum"`
	Value json.RawMessage `json:"value"`
}

// Get point-reads one key from msp's state.
func (d *DB) Get(ctx context.Context, msp, key string) (Row, bool, error) {
	p, err := d.pool(msp)
	if err != nil {
		return Row{}, false, err
	}
	var r Row
	var v []byte
	err = p.QueryRow(ctx, `SELECT block_number, transaction_number, db_value FROM `+d.table+` WHERE key = $1`, d.rowKey(key)).
		Scan(&r.Block, &r.TxNum, &v)
	if errors.Is(err, pgx.ErrNoRows) || missingTable(err) {
		return Row{}, false, nil
	}
	if err != nil {
		return Row{}, false, err
	}
	r.Value = v
	return r, true, nil
}

// Docs lists every record of one doc type in a workspace, oldest first.
func (d *DB) Docs(ctx context.Context, msp, ws, doc string) ([]Row, error) {
	p, err := d.pool(msp)
	if err != nil {
		return nil, err
	}
	rows, err := p.Query(ctx, `SELECT block_number, transaction_number, db_value FROM `+d.table+
		` WHERE db_value->>'ws' = $1 AND db_value->>'doc' = $2 ORDER BY block_number, transaction_number`, ws, doc)
	if missingTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

// All lists every record in a workspace except audit records, oldest first.
func (d *DB) All(ctx context.Context, msp, ws string) ([]Row, error) {
	p, err := d.pool(msp)
	if err != nil {
		return nil, err
	}
	rows, err := p.Query(ctx, `SELECT block_number, transaction_number, db_value FROM `+d.table+
		` WHERE db_value->>'ws' = $1 AND db_value->>'doc' <> $2 ORDER BY block_number, transaction_number`, ws, model.DocAudit)
	if missingTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

// DocsAs decodes Docs into T.
func DocsAs[T any](ctx context.Context, d *DB, msp, ws, doc string) ([]T, error) {
	rows, err := d.Docs(ctx, msp, ws, doc)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(rows))
	for _, r := range rows {
		var v T
		if err := json.Unmarshal(r.Value, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Audit lists a workspace's audit records, newest first.
func (d *DB) Audit(ctx context.Context, msp, ws string, limit int) ([]Row, error) {
	p, err := d.pool(msp)
	if err != nil {
		return nil, err
	}
	rows, err := p.Query(ctx, `SELECT block_number, transaction_number, db_value FROM `+d.table+
		` WHERE db_value->>'ws' = $1 AND db_value->>'doc' = $2 ORDER BY block_number DESC, transaction_number DESC LIMIT $3`, ws, model.DocAudit, limit)
	if missingTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

func collect(rows pgx.Rows) ([]Row, error) {
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var v []byte
		if err := rows.Scan(&r.Block, &r.TxNum, &v); err != nil {
			return nil, err
		}
		r.Value = v
		out = append(out, r)
	}
	return out, rows.Err()
}

// Height is the highest block that has written chaincode state in msp's
// database.
func (d *DB) Height(ctx context.Context, msp string) (uint64, error) {
	p, err := d.pool(msp)
	if err != nil {
		return 0, err
	}
	var h *int64
	err = p.QueryRow(ctx, `SELECT max(block_number) FROM `+d.table).Scan(&h)
	if missingTable(err) || h == nil {
		return 0, nil
	}
	return uint64(*h), err
}

// Ping checks each database answers.
func (d *DB) Ping(ctx context.Context) map[string]error {
	out := map[string]error{}
	for msp, p := range d.pools {
		out[msp] = p.Ping(ctx)
	}
	return out
}

// WaitTx waits until msp's database holds the audit record the chaincode
// writes in every writing transaction (fabric.Visibility).
func (d *DB) WaitTx(ctx context.Context, msp, ws, txID string) error {
	key := model.AuditKey(ws, txID)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, ok, err := d.Get(ctx, msp, key); err == nil && ok {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timed out after 10s")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
	}
}

// Private is what one org's database holds for a private-collection key:
// the value if the org is a member, and the hash every org holds.
type Private struct {
	Collection string          `json:"collection"`
	Member     bool            `json:"member"`
	Value      json.RawMessage `json:"value,omitempty"`
	ValueHash  string          `json:"valueHash,omitempty"` // hex SHA-256, as stored
	Block      uint64          `json:"block,omitempty"`
}

// PrivateView reads a private key from msp's own database.
func (d *DB) PrivateView(ctx context.Context, msp, collection, key string) (Private, error) {
	out := Private{Collection: collection}
	if !ident.MatchString(lower(collection)) {
		return out, errors.New("bad collection name")
	}
	p, err := d.pool(msp)
	if err != nil {
		return out, err
	}
	schema, _, _ := cut(d.table)
	pt := fmt.Sprintf(`%s.%q`, schema, d.ns+"$$p"+collection)
	ht := fmt.Sprintf(`%s.%q`, schema, d.ns+"$$h"+collection)

	var v []byte
	err = p.QueryRow(ctx, `SELECT block_number, db_value FROM `+pt+` WHERE key = $1`,
		[]byte("d"+d.ns+"$$p"+collection+"\x00"+key)).Scan(&out.Block, &v)
	switch {
	case err == nil:
		out.Member, out.Value = true, v
	case errors.Is(err, pgx.ErrNoRows) || missingTable(err):
	default:
		return out, err
	}
	// The hashed table is keyed by the base64 SHA-256 of the key.
	kh := sha256.Sum256([]byte(key))
	var hv []byte
	err = p.QueryRow(ctx, `SELECT db_value FROM `+ht+` WHERE key = $1`,
		[]byte("d"+d.ns+"$$h"+collection+"\x00"+base64.StdEncoding.EncodeToString(kh[:]))).Scan(&hv)
	switch {
	case err == nil:
		out.ValueHash = fmt.Sprintf("%x", decodeHashValue(hv))
	case errors.Is(err, pgx.ErrNoRows) || missingTable(err):
	default:
		return out, err
	}
	return out, nil
}

// decodeHashValue reads the hashed table's value, which Drunix stores as a
// JSON string of "\\x<hex>" or as raw bytes.
func decodeHashValue(b []byte) []byte {
	var s string
	if json.Unmarshal(b, &s) == nil && len(s) > 2 && s[:2] == `\x` {
		var out []byte
		fmt.Sscanf(s[2:], "%x", &out)
		return out
	}
	return b
}

func cut(t string) (string, string, bool) {
	for i := range t {
		if t[i] == '.' {
			return t[:i], t[i+1:], true
		}
	}
	return t, "", false
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func missingTable(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "42P01" || pg.Code == "3F000")
}
