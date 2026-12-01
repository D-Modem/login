// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// sqlSchema: for each driver, the statement that makes the users table
// that the sample queries of [sql] use (username, password, enabled,
// note).  IF NOT EXISTS: a second run changes nothing.
var sqlSchema = map[string]string{
	"mysql": `CREATE TABLE IF NOT EXISTS users (
	username VARCHAR(64) NOT NULL PRIMARY KEY,
	password VARCHAR(255) NOT NULL,
	enabled TINYINT NOT NULL DEFAULT 1,
	note VARCHAR(255) NOT NULL DEFAULT ''
)`,
	"postgres": `CREATE TABLE IF NOT EXISTS users (
	username VARCHAR(64) NOT NULL PRIMARY KEY,
	password TEXT NOT NULL,
	enabled SMALLINT NOT NULL DEFAULT 1,
	note TEXT NOT NULL DEFAULT ''
)`,
	"sqlite": `CREATE TABLE IF NOT EXISTS users (
	username TEXT NOT NULL PRIMARY KEY,
	password TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	note TEXT NOT NULL DEFAULT ''
)`,
}

// SQLSchema: the CREATE TABLE statement that InitSchema runs for the
// driver of [sql] (mysql, postgres or sqlite), for the documentation
// and -init-db's output
func (a *SQL) SQLSchema() string { return sqlSchema[a.driver] }

// InitSchema: the users table made in the database of [sql], if it is
// not there.  For sqlite, the directory of the database file is made
// first.  A table that is there already is not changed.  With the BBS's
// queries (no query set), the BBS makes the table: InitSchema only
// checks that it is there.
func (a *SQL) InitSchema(ctx context.Context) error {
	if a.bbs {
		ctx, cancel := context.WithTimeout(ctx, a.timeout)
		defer cancel()
		return a.checkBBSTable(ctx)
	}
	if a.driver == "sqlite" {
		if dir := sqliteDir(a.dsn); dir != "" {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return err
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	if _, err := a.db.ExecContext(ctx, sqlSchema[a.driver]); err != nil {
		return fmt.Errorf("[sql] create table users: %w", err)
	}
	return nil
}

// AddInitialUser: a row for user in the users table that InitSchema
// made, enabled, with the bcrypt hash of password.  added is false (and
// the row is not changed) when the table has user already.  In the
// BBS's users table, sysop sets the account's sysop flag; the table of
// dmodem-login's own schema keeps note.
func (a *SQL) AddInitialUser(ctx context.Context, user, password, note string, sysop bool) (added bool, err error) {
	if user == "" || password == "" {
		return false, errors.New("the user name and the password must not be empty")
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	if a.bbs {
		return a.addBBSUser(ctx, user, password, sysop)
	}
	p1, p2, p3 := "?", "?", "?"
	if a.driver == "postgres" {
		p1, p2, p3 = "$1", "$2", "$3"
	}
	err = a.db.QueryRowContext(ctx, "SELECT 1 FROM users WHERE username = "+p1, user).Scan(&discard{})
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return false, err
	}
	q := fmt.Sprintf("INSERT INTO users (username, password, enabled, note) VALUES (%s, %s, 1, %s)", p1, p2, p3)
	if _, err := a.db.ExecContext(ctx, q, user, string(h), note); err != nil {
		return false, err
	}
	return true, nil
}

// Close: the connections to the database closed
func (a *SQL) Close() error { return a.db.Close() }

// sqliteDir: the directory of a sqlite dsn that is a file path (with or
// without file: and ?options), or "" for an in-memory database
func sqliteDir(dsn string) string {
	p := strings.TrimPrefix(dsn, "file:")
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	if p == "" || p == ":memory:" {
		return ""
	}
	return filepath.Dir(p)
}
