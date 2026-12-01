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

	"golang.org/x/crypto/bcrypt"
)

// bbsQueries: the queries of the D-Modem BBS's users table (bbs init
// makes it), which [sql] uses when it sets no query: logins (an account
// that is not locked, with a password), password changes, sign-ups
// (locked while pending), the name check and the take-back of a
// sign-up.  Names match in any case, as the BBS's collation says.
type bbsQueries struct {
	query, update, insert, exists, delete string
}

// bbsNoPassword: the BBS's stored password of an account that cannot
// log in by password
const bbsNoPassword = "!"

// bbsInsertArgs: the insert_args of bbsQueries' insert
const bbsInsertArgs = "user password pending now"

// queriesForBBS: bbsQueries with the driver's placeholders ($1 for
// postgres, ? for the others)
func queriesForBBS(driver string) bbsQueries {
	p := func(n int) string {
		if driver == "postgres" {
			return fmt.Sprintf("$%d", n)
		}
		return "?"
	}
	return bbsQueries{
		query:  "SELECT password FROM users WHERE name = " + p(1) + " AND NOT locked AND password <> '" + bbsNoPassword + "'",
		update: "UPDATE users SET password = " + p(1) + " WHERE name = " + p(2),
		insert: "INSERT INTO users (name, password, locked, created) VALUES (" + p(1) + ", " + p(2) + ", " + p(3) + ", " + p(4) + ")",
		exists: "SELECT 1 FROM users WHERE name = " + p(1),
		delete: "DELETE FROM users WHERE name = " + p(1),
	}
}

// IsBBS: whether [sql] uses the BBS's users table (it sets no query)
func (a *SQL) IsBBS() bool { return a.bbs }

// checkBBSTable: an error that names bbs init when the BBS's users
// table is not in the database
func (a *SQL) checkBBSTable(ctx context.Context) error {
	err := a.db.QueryRowContext(ctx, a.existsQuery, "").Scan(&discard{})
	if err == nil || errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return fmt.Errorf("the BBS's users table: %w (bbs init makes it, in the database of bbs.conf's [database])", err)
}

// addBBSUser: a row for user in the BBS's users table, with the bcrypt
// hash of password, sysop as said; added false (and nothing changed)
// when the table has the user
func (a *SQL) addBBSUser(ctx context.Context, user, password string, sysop bool) (bool, error) {
	err := a.db.QueryRowContext(ctx, a.existsQuery, user).Scan(&discard{})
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
	q := "INSERT INTO users (name, password, sysop, created) VALUES (?, ?, ?, ?)"
	if a.driver == "postgres" {
		q = strings.NewReplacer("?, ?, ?, ?", "$1, $2, $3, $4").Replace(q)
	}
	if _, err := a.db.ExecContext(ctx, q, user, string(h), sysop, time.Now().Unix()); err != nil {
		return false, err
	}
	return true, nil
}
