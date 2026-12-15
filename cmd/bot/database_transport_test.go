package main

import (
	"github.com/jackc/pgx/v5"
	"testing"
)

func TestProductionDatabaseTLS(t *testing.T) {
	for _, mode := range []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"} {
		t.Run(mode, func(t *testing.T) {
			c, e := pgx.ParseConfig("postgresql://user:password@db.example.test/database?sslmode=" + mode)
			if e != nil {
				t.Fatal(e)
			}
			e = requireVerifiedDatabaseTLS(c)
			if (e == nil) != (mode == "verify-full") {
				t.Fatalf("unexpected acceptance for %s", mode)
			}
		})
	}
}
