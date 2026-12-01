// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/D-Modem/login/internal/config"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	_ "modernc.org/sqlite"
)

// SQL: query, with the user (and the password, for args = user
// password) as its arguments, returns the stored password of the user
// (checked as hash says), or with hash = none any row for a valid login
type SQL struct {
	driver  string
	dsn     string
	query   string
	args    []string
	scheme  string
	timeout time.Duration
	db      *sql.DB
	// changing passwords (mode = passwd items): update_query with
	// update_args, the password as update_hash says
	updateQuery string
	updateArgs  []string
	updateHash  string
	// new accounts (signups): insert_query with insert_args, the password
	// as insert_hash says; exists_query and delete_query with the user
	insertQuery string
	insertArgs  []string
	insertHash  string
	existsQuery string
	deleteQuery string
	// bbs: no query is set, so the queries are the D-Modem BBS's
	// (bbs_sql.go)
	bbs bool
	// Warning: a word for -check and the log about the configuration
	// ("" for none)
	Warning string
}

var sqlDrivers = map[string]string{
	"mysql":      "mysql",
	"mariadb":    "mysql",
	"postgres":   "postgres",
	"postgresql": "postgres",
	"sqlite":     "sqlite",
	"sqlite3":    "sqlite",
}

// NewSQL: the [sql] backend, its database opened (not yet
// connected); args names the query's parameters (user, password).  The
// database is given by [sql]'s keys driver, host, port or socket,
// username, password, database and options.  Two older forms are also
// read: [sql] driver and dsn, and a [database] section (db) with the
// same keys, each with a warning when it is not used or should move.
// Without query, the queries are those of the D-Modem BBS's users table
// (queriesForBBS); each query that is set takes the place of its own.
func NewSQL(s, db *config.Section) (Authenticator, error) {
	var err error
	a := &SQL{
		query:  s.Get("query", ""),
		args:   config.Fields(strings.ToLower(s.Get("args", "user"))),
		scheme: strings.ToLower(s.Get("hash", "auto")),
	}
	switch {
	case hasConn(s) || s.Has("driver") && !s.Has("dsn"):
		if a.driver, a.dsn, err = connFromSection(s).dsn(); err != nil {
			return nil, fmt.Errorf("[sql] %v", err)
		}
		switch {
		case s.Has("dsn"):
			a.Warning = "[sql] dsn is not used: host, username, password and database are set (remove dsn)"
		case db != nil && hasAny(db):
			a.Warning = "[database] is not used: [sql] has the connection (remove [database])"
		}
	case db != nil && hasAny(db):
		if a.driver, a.dsn, err = connFromSection(db).dsn(); err != nil {
			return nil, fmt.Errorf("[database] %v", err)
		}
		a.Warning = "[database]: move its keys into [sql], where the connection is now"
	case s.Has("dsn"):
		drv := strings.ToLower(s.Get("driver", ""))
		if a.driver = sqlDrivers[drv]; a.driver == "" {
			return nil, fmt.Errorf("[sql] driver: %q (sqlite, postgres, mysql or mariadb)", drv)
		}
		a.dsn = s.Get("dsn", "")
		if a.driver == "postgres" {
			a.dsn = escapeUserinfo(a.dsn)
		}
	default:
		return nil, fmt.Errorf("[sql]: no database (driver, host or socket, username, password, database)")
	}
	// no query: the BBS's users table, each query not set the BBS's
	var def bbsQueries
	if a.bbs = !s.Has("query"); a.bbs {
		def = queriesForBBS(a.driver)
		a.query = def.query
	}
	if a.query == "" {
		return nil, fmt.Errorf("[sql] query: empty")
	}
	for _, arg := range a.args {
		if arg != "user" && arg != "password" {
			return nil, fmt.Errorf("[sql] args: %q (user, password)", arg)
		}
	}
	if a.timeout, err = s.Duration("timeout", 10*time.Second); err != nil {
		return nil, err
	}
	a.updateQuery = s.Get("update_query", def.update)
	a.updateArgs = config.Fields(strings.ToLower(s.Get("update_args", "password user")))
	a.updateHash = strings.ToLower(s.Get("update_hash", "bcrypt"))
	for _, arg := range a.updateArgs {
		if arg != "user" && arg != "password" && arg != "old_password" {
			return nil, fmt.Errorf("[sql] update_args: %q (user, password, old_password)", arg)
		}
	}
	if a.updateHash != "bcrypt" && a.updateHash != "none" {
		return nil, fmt.Errorf("[sql] update_hash: %q (bcrypt, or none: the password as typed, for a query that hashes it)", a.updateHash)
	}
	a.insertQuery = s.Get("insert_query", def.insert)
	insertArgs := "user password"
	if a.bbs && !s.Has("insert_query") {
		insertArgs = bbsInsertArgs
	}
	a.insertArgs = config.Fields(strings.ToLower(s.Get("insert_args", insertArgs)))
	a.insertHash = strings.ToLower(s.Get("insert_hash", a.updateHash))
	a.existsQuery = s.Get("exists_query", def.exists)
	a.deleteQuery = s.Get("delete_query", def.delete)
	for _, arg := range a.insertArgs {
		if arg != "user" && arg != "password" && arg != "pending" && arg != "note" && arg != "now" {
			return nil, fmt.Errorf("[sql] insert_args: %q (user, password, pending, note, now)", arg)
		}
	}
	if a.insertQuery != "" && !contains(a.insertArgs, "user") {
		return nil, fmt.Errorf("[sql] insert_args: no user")
	}
	if a.insertHash != "bcrypt" && a.insertHash != "none" {
		return nil, fmt.Errorf("[sql] insert_hash: %q (bcrypt, or none: the password as typed, for a query that hashes it)", a.insertHash)
	}
	// opening does not connect: a database that is down only fails the
	// logins that reach it
	if a.db, err = sql.Open(a.driver, a.dsn); err != nil {
		return nil, fmt.Errorf("[sql] %v", err)
	}
	a.db.SetMaxOpenConns(1)
	return a, nil
}

// Name: the backend's Name, for {auth} and the log
func (a *SQL) Name() string { return "sql" }

// Authenticate: the query's row for the user, its first column the
// stored hash checked against the password (hash = none: a row is enough)
func (a *SQL) Authenticate(ctx context.Context, user, password string) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	args := make([]any, len(a.args))
	for i, arg := range a.args {
		if arg == "user" {
			args[i] = user
		} else {
			args[i] = password
		}
	}
	var stored sql.NullString
	row := a.db.QueryRowContext(ctx, a.query, args...)
	var err error
	if a.scheme == "none" {
		err = row.Scan(&discard{})
	} else {
		err = row.Scan(&stored)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoUser
	}
	if err != nil {
		return err
	}
	if a.scheme == "none" {
		return nil
	}
	if !stored.Valid {
		return ErrBadPassword
	}
	ok, err := CheckPassword(stored.String, password, a.scheme)
	if err != nil {
		return fmt.Errorf("user %s: %v", user, err)
	}
	if !ok {
		return ErrBadPassword
	}
	return nil
}

// discard scans and drops a column of any type
type discard struct{}

// Scan: drops the column (sql.Scanner)
func (*discard) Scan(any) error { return nil }
