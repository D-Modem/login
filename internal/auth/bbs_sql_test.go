// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/login/internal/config"
)

// bbsUsersSQLite: the columns of the BBS's users table (SQLite) that
// the BBS's queries use, as bbs init makes them
const bbsUsersSQLite = `CREATE TABLE users (
	id INTEGER PRIMARY KEY,
	name TEXT COLLATE NOCASE NOT NULL UNIQUE,
	password TEXT NOT NULL,
	sysop INTEGER NOT NULL DEFAULT FALSE,
	locked INTEGER NOT NULL DEFAULT FALSE,
	created INTEGER NOT NULL
)`

// TestBBSQueries: [sql] with no query uses the BBS's users table:
// -init-db's checks and first user, logins (not locked, not "!"),
// sign-ups (locked while pending), the name check in any case, password
// changes and the take-back of a sign-up
func TestBBSQueries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bbs.db")
	sec := &config.Section{Name: "sql", Vals: map[string]string{"driver": "sqlite", "database": path}}
	a, err := NewSQL(sec, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := a.(*SQL)
	defer s.Close()
	ctx := context.Background()
	if !s.IsBBS() || !s.CanCreate() || !s.CanLock() || !s.CanChangePassword() {
		t.Fatalf("not the BBS's queries: %+v", s)
	}
	if err := s.InitSchema(ctx); err == nil || !strings.Contains(err.Error(), "bbs init") {
		t.Errorf("no table: %v", err)
	}
	db, _ := sql.Open("sqlite", path)
	defer db.Close()
	if _, err := db.Exec(bbsUsersSQLite); err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO users (name, password, created) VALUES ('upstream', '!', 1)`)
	if err := s.InitSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if added, err := s.AddInitialUser(ctx, "Sysop", "secret", "init-db", true); err != nil || !added {
		t.Fatalf("add: %v %v", added, err)
	}
	if added, _ := s.AddInitialUser(ctx, "SYSOP", "other", "", false); added {
		t.Error("added SYSOP a second time")
	}
	var op int
	db.QueryRow(`SELECT sysop FROM users WHERE name = 'sysop'`).Scan(&op)
	if op != 1 {
		t.Error("-sysop: not a sysop")
	}
	if err := s.Authenticate(ctx, "sysop", "secret"); err != nil {
		t.Errorf("login: %v", err)
	}
	if err := s.Authenticate(ctx, "upstream", "!"); err != ErrNoUser {
		t.Errorf("no password (!): %v", err)
	}

	if err := s.CreateUser(ctx, NewAccount{User: "bob", Password: "pw", Pending: true}); err != nil {
		t.Fatal(err)
	}
	if has, known, _ := s.HasUser(ctx, "BOB"); !has || !known {
		t.Error("exists_query: no BOB")
	}
	if err := s.Authenticate(ctx, "bob", "pw"); err != ErrNoUser {
		t.Errorf("pending (locked) bob logged in: %v", err)
	}
	var created int64
	db.QueryRow(`SELECT created FROM users WHERE name = 'bob'`).Scan(&created)
	if created < 1700000000 {
		t.Errorf("created %d, not now", created)
	}
	if err := s.RemoveUser(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if has, _, _ := s.HasUser(ctx, "bob"); has {
		t.Error("delete_query: bob is there")
	}

	if err := s.CreateUser(ctx, NewAccount{User: "carol", Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangePassword(ctx, nil, "carol", "pw", "new"); err != nil {
		t.Fatal(err)
	}
	if err := s.Authenticate(ctx, "carol", "new"); err != nil {
		t.Errorf("after the change: %v", err)
	}
}

// TestBBSQueriesPostgres: the BBS's queries have $n placeholders for
// postgres; a query that is set takes the place of its default only
func TestBBSQueriesPostgres(t *testing.T) {
	q := queriesForBBS("postgres")
	if !strings.Contains(q.insert, "($1, $2, $3, $4)") || !strings.Contains(q.update, "$2") || strings.Contains(q.query, "?") {
		t.Errorf("%+v", q)
	}
	a, err := NewSQL(&config.Section{Name: "sql", Vals: map[string]string{"driver": "sqlite", "database": ":memory:",
		"query": "SELECT password FROM accounts WHERE login = ?"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := a.(*SQL)
	s.Close()
	if s.IsBBS() || s.CanCreate() || s.existsQuery != "" {
		t.Errorf("query set: BBS defaults used: %+v", s)
	}
}
