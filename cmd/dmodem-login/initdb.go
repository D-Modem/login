// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/D-Modem/login/internal/auth"
	"github.com/D-Modem/login/internal/confedit"
	"github.com/D-Modem/login/internal/config"
)

// runInitDB: -init-db: the users table made in the database ([database],
// or [sql]'s dsn) of the configuration file at path (if it is not
// there); with user, a row for
// that user (its password read from stdin) if the table does not have
// it; with sysop, the user also put in [groups] sysops.  Each step that
// is done already is skipped, so a second run is safe.  The exit status.
func runInitDB(path string, initDB bool, user string, sysop bool) int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "dmodem-login:", err)
		return 1
	}
	if !initDB {
		return fail(errors.New("-init-user and -sysop need -init-db"))
	}
	if sysop && user == "" {
		return fail(errors.New("-sysop needs -init-user"))
	}
	c, err := config.Parse(path)
	if err != nil {
		return fail(err)
	}
	if c.ByName["sql"] == nil {
		return fail(fmt.Errorf("%s: no [sql] section", path))
	}
	a, err := auth.NewSQL(c.Section("sql"), c.Section("database"))
	if err != nil {
		return fail(err)
	}
	db := a.(*auth.SQL)
	defer db.Close()
	if db.Warning != "" {
		fmt.Fprintln(os.Stderr, "dmodem-login: warning:", db.Warning)
	}
	ctx := context.Background()
	if err := db.InitSchema(ctx); err != nil {
		return fail(err)
	}
	fmt.Println("users table: ready")
	if user == "" {
		return 0
	}
	pw, err := readPassword("Password for " + user + ": ")
	if err != nil {
		return fail(err)
	}
	if xtermIsStdin() {
		again, err := readPassword("Password again: ")
		if err != nil {
			return fail(err)
		}
		if again != pw {
			return fail(errors.New("the passwords are not the same"))
		}
	}
	added, err := db.AddInitialUser(ctx, user, pw, "init-db")
	if err != nil {
		return fail(fmt.Errorf("user %s: %w", user, err))
	}
	if added {
		fmt.Printf("user %s: added\n", user)
	} else {
		fmt.Printf("user %s: in the table already, not changed\n", user)
	}
	if !sysop {
		return 0
	}
	added, err = addToGroup(path, "sysops", user)
	if err != nil {
		return fail(err)
	}
	if added {
		fmt.Printf("user %s: added to [groups] sysops\n", user)
	} else {
		fmt.Printf("user %s: in [groups] sysops already\n", user)
	}
	return 0
}

// xtermIsStdin: whether stdin is a terminal (a password typed by a
// person is asked for twice)
func xtermIsStdin() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// addToGroup: user put in [groups] group of the configuration file at
// path (its other lines kept); false when the group has user already
func addToGroup(path, group, user string) (bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	doc := confedit.Parse(string(b))
	cur, _ := doc.Get("groups", group)
	members := config.Fields(cur)
	for _, m := range members {
		if strings.EqualFold(m, user) {
			return false, nil
		}
	}
	doc.Set("groups", group, strings.Join(append(members, user), " "))
	if err := writeConf(path, doc.String()); err != nil {
		return false, err
	}
	return true, nil
}
