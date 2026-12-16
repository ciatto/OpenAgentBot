package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDatabasePoolLeavesRollingHeadroomAndReleasesIdle(t *testing.T) {
	t.Setenv("AGENTBOT_DB_MAX_CONNS", "")
	t.Setenv("CIATTO_BOT_DB_MAX_CONNS", "")
	c, err := pgxpool.ParseConfig("postgresql://db.example.test/lab?pool_max_conns=12&pool_min_conns=10")
	if err != nil {
		t.Fatal(err)
	}
	if err = configureDatabasePool(c); err != nil {
		t.Fatal(err)
	}
	if c.MaxConns != 4 || c.MinConns != 0 || c.MinIdleConns != 0 || c.MaxConnIdleTime != time.Minute || c.HealthCheckPeriod != 15*time.Second {
		t.Fatalf("unexpected pool policy: max=%d min=%d idle=%s health=%s", c.MaxConns, c.MinConns, c.MaxConnIdleTime, c.HealthCheckPeriod)
	}
	for _, value := range []string{"1", "33", "invalid", "0", "-1"} {
		t.Setenv("CIATTO_BOT_DB_MAX_CONNS", value)
		if configureDatabasePool(c) == nil {
			t.Fatalf("invalid pool size accepted: %s", value)
		}
	}
	t.Setenv("CIATTO_BOT_DB_MAX_CONNS", "6")
	if err = configureDatabasePool(c); err != nil || c.MaxConns != 6 {
		t.Fatalf("explicit ceiling: %d %v", c.MaxConns, err)
	}
	t.Setenv("AGENTBOT_DB_MAX_CONNS", "7")
	if err = configureDatabasePool(c); err != nil || c.MaxConns != 7 {
		t.Fatalf("AgentBot setting must take precedence: %d %v", c.MaxConns, err)
	}
	t.Setenv("AGENTBOT_DB_MAX_CONNS", "invalid")
	if err = configureDatabasePool(c); err == nil {
		t.Fatal("invalid canonical AgentBot pool setting accepted")
	}
}

func TestTwoRollingPoolsFitRealPostgresRoleQuota(t *testing.T) {
	a := testDB(t)
	t.Setenv("AGENTBOT_DB_MAX_CONNS", "")
	t.Setenv("CIATTO_BOT_DB_MAX_CONNS", "")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	role := newID("pool_role")
	password := newID("lab_only")
	var createSQL string
	if err := a.db.pool.QueryRow(ctx, "SELECT format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE CONNECTION LIMIT 12 PASSWORD %L',$1::text,$2::text)", role, password).Scan(&createSQL); err != nil {
		t.Fatal("role fixture preparation failed")
	}
	if _, err := a.db.pool.Exec(ctx, createSQL); err != nil {
		t.Fatal("limited lab role creation failed")
	}
	var pools []*pgxpool.Pool
	var held []*pgxpool.Conn
	t.Cleanup(func() {
		for _, c := range held {
			c.Release()
		}
		for _, p := range pools {
			p.Close()
		}
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if _, err := a.db.pool.Exec(cleanup, "DROP ROLE "+pgx.Identifier{role}.Sanitize()); err != nil {
			t.Error("limited lab role cleanup failed")
		}
	})
	newPool := func(legacy bool) *pgxpool.Pool {
		c, err := pgxpool.ParseConfig(os.Getenv("CIATTO_BOT_TEST_DATABASE_URL"))
		if err != nil {
			t.Fatal("lab pool config invalid")
		}
		c.ConnConfig.User, c.ConnConfig.Password = role, password
		if err = configureDatabasePool(c); err != nil {
			t.Fatal(err)
		}
		if legacy {
			c.MaxConns = 12
		}
		p, err := pgxpool.NewWithConfig(ctx, c)
		if err != nil {
			t.Fatal("lab pool creation failed")
		}
		pools = append(pools, p)
		return p
	}
	acquire := func(p *pgxpool.Pool, n int) {
		for i := 0; i < n; i++ {
			c, err := p.Acquire(ctx)
			if err != nil {
				t.Fatal("lab role connection unavailable")
			}
			held = append(held, c)
		}
	}
	legacy := newPool(true)
	acquire(legacy, 12)
	canary := newPool(false)
	err := canary.Ping(ctx)
	var pgerr *pgconn.PgError
	if !errors.As(err, &pgerr) || pgerr.Code != "53300" {
		t.Fatal("legacy pool did not reproduce the role-quota deployment failure")
	}
	for _, c := range held {
		c.Release()
	}
	held = nil
	legacy.Close()
	canary.Close()
	oldFixed, newFixed := newPool(false), newPool(false)
	acquire(oldFixed, 4)
	acquire(newFixed, 4)
	if oldFixed.Stat().AcquiredConns() != 4 || newFixed.Stat().AcquiredConns() != 4 {
		t.Fatal("rolling pools did not acquire their separate ceilings")
	}
}
