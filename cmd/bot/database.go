package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/tls"
	_ "embed"
	"encoding/base64"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

type database struct {
	nanoReady bool
	pool      *pgxpool.Pool
	cipher    cipher.AEAD
}

func openDB(ctx context.Context, cfg config) (*database, error) {
	key, err := base64.StdEncoding.DecodeString(cfg.encryptionKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("CIATTO_BOT_ENCRYPTION_KEY must be a base64 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	c, err := pgxpool.ParseConfig(cfg.databaseURL)
	if err != nil {
		return nil, errors.New("DATABASE_URL is invalid")
	}
	if cfg.environment == "production" {
		if err := requireVerifiedDatabaseTLS(c.ConnConfig); err != nil {
			return nil, err
		}
	}
	if err := configureDatabasePool(c); err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, c)
	if err != nil {
		return nil, err
	}
	db := &database{pool: pool, cipher: aead}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	if envOr("AUTO_MIGRATE", "false") == "true" {
		tx, e := pool.Begin(ctx)
		if e != nil {
			return nil, e
		}
		defer tx.Rollback(ctx)
		if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(71429031001)"); e == nil {
			_, e = tx.Exec(ctx, schema)
		}
		if e != nil {
			pool.Close()
			return nil, e
		}
		if e = tx.Commit(ctx); e != nil {
			pool.Close()
			return nil, e
		}
	}
	// Existing installations can keep using MLX before the additive Nano migration.
	if err = pool.QueryRow(ctx, "SELECT to_regclass('bot_nano_jobs') IS NOT NULL AND to_regclass('bot_nano_versions') IS NOT NULL").Scan(&db.nanoReady); err != nil {
		pool.Close()
		return nil, err
	}
	return db, nil
}
func (d *database) seal(value, scope string) ([]byte, error) {
	nonce := make([]byte, d.cipher.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return d.cipher.Seal(nonce, nonce, []byte(value), []byte(scope)), nil
}
func (d *database) open(value []byte, scope string) (string, error) {
	n := d.cipher.NonceSize()
	if len(value) < n {
		return "", errors.New("invalid ciphertext")
	}
	v, e := d.cipher.Open(nil, value[:n], value[n:], []byte(scope))
	return string(v), e
}
func (d *database) Get(ctx context.Context, key string) (string, error) {
	var b []byte
	err := d.pool.QueryRow(ctx, "SELECT value FROM bot_sessions WHERE key=$1 AND expires_at>now()", key).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errSessionNotFound
	}
	if err != nil {
		return "", err
	}
	return d.open(b, key)
}

// GetAndDelete atomically consumes a short-lived session value. The ciphertext
// is returned by the same DELETE statement that removes it, preventing two
// concurrent exchanges from redeeming the same one-time handoff code.
func (d *database) GetAndDelete(ctx context.Context, key string) (string, error) {
	var b []byte
	err := d.pool.QueryRow(ctx, "DELETE FROM bot_sessions WHERE key=$1 AND expires_at>now() RETURNING value", key).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errSessionNotFound
	}
	if err != nil {
		return "", err
	}
	return d.open(b, key)
}
func (d *database) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	b, e := d.seal(value, key)
	if e != nil {
		return e
	}
	_, e = d.pool.Exec(ctx, "INSERT INTO bot_sessions(key,value,expires_at) VALUES($1,$2,$3) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,expires_at=EXCLUDED.expires_at", key, b, time.Now().Add(ttl))
	return e
}
func (d *database) Delete(ctx context.Context, keys ...string) error {
	_, e := d.pool.Exec(ctx, "DELETE FROM bot_sessions WHERE key=ANY($1)", keys)
	return e
}
func (d *database) AcquireFence(ctx context.Context, key string, ttl time.Duration) (string, bool, error) {
	token, e := randomID(32)
	if e != nil {
		return "", false, e
	}
	b, e := d.seal(token, key)
	if e != nil {
		return "", false, e
	}
	tag, e := d.pool.Exec(ctx, "INSERT INTO bot_sessions(key,value,expires_at) VALUES($1,$2,$3) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,expires_at=EXCLUDED.expires_at WHERE bot_sessions.expires_at<=now()", key, b, time.Now().Add(ttl))
	return token, e == nil && tag.RowsAffected() == 1, e
}
func (d *database) fence(ctx context.Context, key, token, valueKey, value string, ttl time.Duration, remove bool) (bool, error) {
	tx, e := d.pool.Begin(ctx)
	if e != nil {
		return false, e
	}
	defer tx.Rollback(ctx)
	var b []byte
	e = tx.QueryRow(ctx, "SELECT value FROM bot_sessions WHERE key=$1 AND expires_at>now() FOR UPDATE", key).Scan(&b)
	if errors.Is(e, pgx.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	v, e := d.open(b, key)
	if e != nil || v != token {
		return false, e
	}
	if valueKey != "" {
		if remove {
			_, e = tx.Exec(ctx, "DELETE FROM bot_sessions WHERE key=$1", valueKey)
		} else {
			b, e = d.seal(value, valueKey)
			if e == nil {
				_, e = tx.Exec(ctx, "INSERT INTO bot_sessions(key,value,expires_at) VALUES($1,$2,$3) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,expires_at=EXCLUDED.expires_at", valueKey, b, time.Now().Add(ttl))
			}
		}
	}
	if e != nil {
		return false, e
	}
	_, e = tx.Exec(ctx, "DELETE FROM bot_sessions WHERE key=$1", key)
	if e != nil {
		return false, e
	}
	e = tx.Commit(ctx)
	return e == nil, e
}
func (d *database) CommitFence(ctx context.Context, k, t, vk, v string, ttl time.Duration) (bool, error) {
	return d.fence(ctx, k, t, vk, v, ttl, false)
}
func (d *database) DeleteIfFence(ctx context.Context, k, t, vk string) (bool, error) {
	return d.fence(ctx, k, t, vk, "", 0, true)
}
func (d *database) ReleaseFence(ctx context.Context, k, t string) (bool, error) {
	return d.fence(ctx, k, t, "", "", 0, true)
}
func (d *database) RevokeFencedValue(ctx context.Context, vk, k string) error {
	return d.Delete(ctx, vk, k)
}

func requireVerifiedDatabaseTLS(c *pgx.ConnConfig) error {
	if c.TLSConfig == nil || c.TLSConfig.InsecureSkipVerify || c.TLSConfig.ServerName == "" || len(c.Fallbacks) != 0 {
		return errors.New("production database requires verified TLS without fallbacks")
	}
	if c.TLSConfig.MinVersion < tls.VersionTLS12 {
		c.TLSConfig.MinVersion = tls.VersionTLS12
	}
	return nil
}

// Leave room for both sides of a rolling update under the Data role quota.
// This is a per-process pool ceiling, never a change to the database quota.
func configureDatabasePool(c *pgxpool.Config) error {
	maxConns := 4
	if raw := agentBotEnv("CIATTO_BOT_DB_MAX_CONNS"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 2 || value > 32 {
			return errors.New("AGENTBOT_DB_MAX_CONNS must be an integer between 2 and 32")
		}
		maxConns = value
	}
	c.MaxConns = int32(maxConns)
	c.MinConns = 0
	c.MinIdleConns = 0
	c.MaxConnLifetime = 30 * time.Minute
	c.MaxConnIdleTime = time.Minute
	c.HealthCheckPeriod = 15 * time.Second
	return nil
}
