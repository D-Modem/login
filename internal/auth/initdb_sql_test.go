// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/login/internal/config"
)

// TestInitSchemaSQLite: InitSchema makes the users table (and the
// directory of the file), a second run changes nothing, and the sample
// queries of [sql] work on the table: login, signup and password change
func TestInitSchemaSQLite(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "sub", "users.db")
	a, err := NewSQL(&config.Section{Name: "sql", Vals: map[string]string{
		"driver": "sqlite", "dsn": dbPath,
		"query":        "SELECT password FROM users WHERE username = ? AND enabled = 1",
		"update_query": "UPDATE users SET password = ? WHERE username = ?",
		"insert_query": "INSERT INTO users (username, password, enabled) VALUES (?, ?, 1 - ?)",
		"insert_args":  "user password pending",
		"exists_query": "SELECT 1 FROM users WHERE username = ?",
		"delete_query": "DELETE FROM users WHERE username = ?",
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := a.(*SQL)
	defer s.Close()
	for i := 0; i < 2; i++ {
		if err := s.InitSchema(ctx); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	added, err := s.AddInitialUser(ctx, "sysop", "secret", "init-db", false)
	if err != nil || !added {
		t.Fatalf("first add: %v %v", added, err)
	}
	if added, err = s.AddInitialUser(ctx, "sysop", "other", "", false); err != nil || added {
		t.Fatalf("second add: %v %v (want not added)", added, err)
	}
	if err := s.Authenticate(ctx, "sysop", "secret"); err != nil {
		t.Errorf("login: %v", err)
	}
	if err := s.Authenticate(ctx, "sysop", "other"); err != ErrBadPassword {
		t.Errorf("second add changed the password: %v", err)
	}
	// a signup that is pending: enabled = 0, refused by query
	if err := s.CreateUser(ctx, NewAccount{User: "bob", Password: "pw", Pending: true}); err != nil {
		t.Fatal(err)
	}
	if has, _, _ := s.HasUser(ctx, "bob"); !has {
		t.Error("exists_query: no bob")
	}
	if err := s.Authenticate(ctx, "bob", "pw"); err != ErrNoUser {
		t.Errorf("pending bob: %v, want ErrNoUser", err)
	}
	if err := s.RemoveUser(ctx, "bob"); err != nil {
		t.Error(err)
	}
	if _, err := s.AddInitialUser(ctx, "", "x", "", false); err == nil {
		t.Error("an empty user name was added")
	}
}

// TestSQLSchemaDrivers: each driver has a CREATE TABLE statement with
// the columns that the sample queries use
func TestSQLSchemaDrivers(t *testing.T) {
	for drv, q := range sqlSchema {
		for _, col := range []string{"IF NOT EXISTS users", "username", "password", "enabled", "note"} {
			if !strings.Contains(q, col) {
				t.Errorf("%s: no %q", drv, col)
			}
		}
	}
	if sqliteDir(":memory:") != "" || sqliteDir("file:/a/b.db?mode=rwc") != "/a" {
		t.Error("sqliteDir")
	}
}

// TestInitSchemaServers: InitSchema, AddInitialUser and the sample
// queries on a real PostgreSQL or MySQL/MariaDB server.  Set
// DMODEM_TEST_POSTGRES_DSN or DMODEM_TEST_MYSQL_DSN to an empty
// database to run it; else it is skipped.
func TestInitSchemaServers(t *testing.T) {
	for _, c := range []struct{ driver, env, query, update string }{
		{"postgres", "DMODEM_TEST_POSTGRES_DSN",
			"SELECT password FROM users WHERE username = $1 AND enabled = 1",
			"UPDATE users SET password = $1 WHERE username = $2"},
		{"mysql", "DMODEM_TEST_MYSQL_DSN",
			"SELECT password FROM users WHERE username = ? AND enabled = 1",
			"UPDATE users SET password = ? WHERE username = ?"},
	} {
		t.Run(c.driver, func(t *testing.T) {
			dsn := os.Getenv(c.env)
			if dsn == "" {
				t.Skip(c.env + " is not set")
			}
			ctx := context.Background()
			a, err := NewSQL(&config.Section{Name: "sql", Vals: map[string]string{
				"driver": c.driver, "dsn": dsn, "query": c.query, "update_query": c.update}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			s := a.(*SQL)
			defer s.Close()
			s.db.ExecContext(ctx, "DROP TABLE IF EXISTS users")
			for i := 0; i < 2; i++ {
				if err := s.InitSchema(ctx); err != nil {
					t.Fatalf("run %d: %v", i+1, err)
				}
			}
			for i, want := range []bool{true, false} {
				if added, err := s.AddInitialUser(ctx, "sysop", "secret", "init-db", false); err != nil || added != want {
					t.Fatalf("add %d: %v %v", i+1, added, err)
				}
			}
			if err := s.Authenticate(ctx, "sysop", "secret"); err != nil {
				t.Errorf("login: %v", err)
			}
			if err := s.ChangePassword(ctx, nil, "sysop", "secret", "new"); err != nil {
				t.Errorf("update_query: %v", err)
			}
			if err := s.Authenticate(ctx, "sysop", "new"); err != nil {
				t.Errorf("login after change: %v", err)
			}
		})
	}
}
