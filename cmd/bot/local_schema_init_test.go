package main

import "testing"

func TestOpenLocalSchemaTarget(t *testing.T) {
	const db = "agentbot_local_fixture"
	const owner = "agentbot_fixture_owner"
	// Remove inherited service settings from the fixture only.
	for _, key := range []string{"PGSERVICE", "PGSERVICEFILE", "PGOPTIONS", "PGAPPNAME", "PGSSLMODE", "PGHOSTADDR", "PGTARGETSESSIONATTRS", "PGCHANNELBINDING"} {
		t.Setenv(key, "")
	}
	good := "postgresql://" + owner + ":synthetic@127.0.0.1:5432/" + db + "?sslmode=disable"
	if _, err := localSchemaTarget(good, db, owner, "development"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ raw, db, owner, env string }{
		{good, db, owner, "production"},
		{good, "postgres", owner, "development"},
		{good, db, "other", "development"},
		{"postgresql://" + owner + ":synthetic@192.0.2.1:5432/" + db + "?sslmode=disable", db, owner, "development"},
		{"postgresql://" + owner + ":synthetic@localhost:5432/" + db + "?sslmode=disable", db, owner, "development"},
		{good + "&options=-c%20role=other", db, owner, "development"},
		{good + "#", db, owner, "development"},
		{"postgresql://" + owner + "@127.0.0.1:5432/" + db + "?sslmode=disable", db, owner, "development"},
		{"postgresql://" + owner + ":synthetic@127.0.0.1:5432/" + db + "?sslmode=require", db, owner, "development"},
	} {
		if _, err := localSchemaTarget(c.raw, c.db, c.owner, c.env); err == nil {
			t.Fatal("unsafe target accepted")
		}
	}
}
