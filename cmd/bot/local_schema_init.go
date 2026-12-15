package main

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var localDBName = regexp.MustCompile(`^agentbot_local_[a-z0-9_]{1,40}$`)
var localDBOwner = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// Only a dedicated, explicitly named local development database is eligible.
// Never reuse the private migration runner, a hosted database, or its grants.
func localSchemaTarget(raw, expectedDB, expectedOwner, environment string) (*pgx.ConnConfig, error) {
	invalid := errors.New("local schema initialization requires an explicit dedicated loopback database and owner")
	if environment != "" && environment != "development" {
		return nil, invalid
	}
	if !localDBName.MatchString(expectedDB) || !localDBOwner.MatchString(expectedOwner) {
		return nil, invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "postgresql" || u.User == nil || u.User.Username() != expectedOwner || u.Path != "/"+expectedDB || u.RawPath != "" || u.Fragment != "" || strings.Contains(raw, "#") || u.Opaque != "" {
		return nil, invalid
	}
	ip := net.ParseIP(u.Hostname())
	port, err := strconv.Atoi(u.Port())
	if ip == nil || !ip.IsLoopback() || err != nil || port < 1 || port > 65535 || u.RawQuery != "sslmode=disable" {
		return nil, invalid
	}
	if password, present := u.User.Password(); !present || password == "" {
		return nil, invalid
	}
	cfg, err := pgx.ParseConfig(raw)
	if err != nil || cfg.Host != u.Hostname() || int(cfg.Port) != port || cfg.Database != expectedDB || cfg.User != expectedOwner || cfg.TLSConfig != nil || len(cfg.Fallbacks) != 0 || len(cfg.RuntimeParams) != 0 {
		return nil, invalid
	}
	cfg.ConnectTimeout = 5 * time.Second
	return cfg, nil
}

func initEmptyLocalDBFromEnv() error {
	raw, err := secretValue("DATABASE_URL")
	if err != nil {
		return errors.New("cannot read local database configuration")
	}
	cfg, err := localSchemaTarget(raw, os.Getenv("AGENTBOT_INIT_DATABASE"), os.Getenv("AGENTBOT_INIT_OWNER"), os.Getenv("ENVIRONMENT"))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return errors.New("local database connection failed")
	}
	defer conn.Close(context.Background())
	return initializeEmptyLocalSchema(ctx, conn, cfg.Database, cfg.User)
}

func initializeEmptyLocalSchema(ctx context.Context, conn *pgx.Conn, expectedDB, expectedOwner string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return errors.New("local schema transaction failed")
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='30s'; SET LOCAL search_path=public,pg_catalog`); err != nil {
		return errors.New("local schema session setup failed")
	}
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(71429031001)"); err != nil {
		return errors.New("local schema lock failed")
	}
	var db, user, owner string
	var elevated, busy, nonempty bool
	err = tx.QueryRow(ctx, `SELECT current_database(),current_user,pg_get_userbyid(d.datdba),
 (r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls OR EXISTS(SELECT 1 FROM pg_auth_members m WHERE m.member=r.oid)),
 EXISTS(SELECT 1 FROM pg_stat_activity a WHERE a.datid=d.oid AND a.pid<>pg_backend_pid()),
 (EXISTS(SELECT 1 FROM pg_namespace n WHERE n.nspname NOT IN ('public','pg_catalog','information_schema','pg_toast') AND n.nspname NOT LIKE 'pg_temp_%' AND n.nspname NOT LIKE 'pg_toast_temp_%')
 OR EXISTS(SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public')
 OR EXISTS(SELECT 1 FROM pg_proc f JOIN pg_namespace n ON n.oid=f.pronamespace WHERE n.nspname='public')
 OR EXISTS(SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid=t.typnamespace WHERE n.nspname='public')
 OR EXISTS(SELECT 1 FROM pg_extension WHERE extname<>'plpgsql')
 OR EXISTS(SELECT 1 FROM pg_depend x JOIN pg_namespace n ON x.refobjid=n.oid WHERE x.refclassid='pg_namespace'::regclass AND n.nspname='public')
 OR EXISTS(SELECT 1 FROM pg_event_trigger)
 OR EXISTS(SELECT 1 FROM pg_largeobject_metadata)
 OR EXISTS(SELECT 1 FROM pg_prepared_xacts WHERE database=current_database()))
 FROM pg_database d JOIN pg_roles r ON r.rolname=current_user WHERE d.datname=current_database()`).Scan(&db, &user, &owner, &elevated, &busy, &nonempty)
	if err != nil || db != expectedDB || user != expectedOwner || owner != expectedOwner || elevated || busy || nonempty {
		return errors.New("refusing database: identity, privileges, exclusive use or empty-schema check failed")
	}
	if _, err = tx.Exec(ctx, schema); err != nil {
		return errors.New("local schema initialization failed; transaction rolled back")
	}
	if err = tx.Commit(ctx); err != nil {
		return errors.New("local schema commit failed")
	}
	return nil
}
