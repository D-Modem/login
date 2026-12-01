// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"context"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/login/internal/config"
	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
)

// hard: a password with every character a URL or a DSN gives a meaning
const hard = `s3cr^t:@/?#&=%+ ;'"\()[]`

// section: a [database] section of vals
func section(vals map[string]string) *config.Section {
	return &config.Section{Name: "database", Vals: vals}
}

// TestDatabaseDSN: [database]'s parts make each driver's DSN, the
// password read back from it as it was typed
func TestDatabaseDSN(t *testing.T) {
	drv, dsn, err := connFromSection(section(map[string]string{"driver": "mariadb", "host": "db.example.org:3307",
		"username": "modem", "password": hard, "database": "bbs", "options": "tls=skip-verify"})).dsn()
	if err != nil || drv != "mysql" {
		t.Fatal(drv, err)
	}
	mc, err := mysql.ParseDSN(dsn)
	if err != nil || mc.Passwd != hard || mc.User != "modem" || mc.Addr != "db.example.org:3307" || mc.DBName != "bbs" || mc.TLSConfig != "skip-verify" {
		t.Errorf("%s: %v %+v", dsn, err, mc)
	}
	_, dsn, _ = connFromSection(section(map[string]string{"driver": "mysql", "socket": "/run/mysqld/mysqld.sock",
		"username": "modem", "password": "p", "database": "bbs"})).dsn()
	if mc, err = mysql.ParseDSN(dsn); err != nil || mc.Net != "unix" || mc.Addr != "/run/mysqld/mysqld.sock" {
		t.Errorf("%s: %v %+v", dsn, err, mc)
	}

	drv, dsn, err = connFromSection(section(map[string]string{"driver": "postgresql", "host": "db.example.org",
		"username": "modem", "password": hard, "database": "bbs", "options": "sslmode=disable"})).dsn()
	if err != nil || drv != "postgres" {
		t.Fatal(drv, err)
	}
	want := `host='db.example.org' user='modem' password='s3cr^t:@/?#&=%+ ;\'"\\()[]' dbname='bbs' sslmode='disable'`
	if dsn != want {
		t.Errorf("postgres dsn\n%s, not\n%s", dsn, want)
	}
	if _, err := pq.NewConnector(dsn); err != nil {
		t.Errorf("lib/pq: %v", err)
	}
	_, dsn, _ = connFromSection(section(map[string]string{"driver": "postgres", "socket": "/run/postgresql",
		"database": "bbs"})).dsn()
	if dsn != `host='/run/postgresql' dbname='bbs'` {
		t.Errorf("socket: %s", dsn)
	}

	for _, bad := range []map[string]string{
		{"driver": "oracle", "database": "x"},
		{"driver": "postgres"},
		{"driver": "postgres", "host": "h", "socket": "/s", "database": "x"},
		{"driver": "sqlite", "database": "x", "password": "p"},
		{"driver": "mysql", "host": "h:1", "port": "2", "database": "x"},
		{"driver": "mysql", "database": "x", "options": "novalue"},
	} {
		if _, dsn, err := connFromSection(section(bad)).dsn(); err == nil {
			t.Errorf("%v: %s, not an error", bad, dsn)
		}
	}
}

// TestSQLConnection: NewSQL takes the database from [sql]'s keys (the
// users table made and used in the SQLite file they name), with a
// warning when the old dsn or [database] is also set; [database] alone
// still works, with a warning to move its keys
func TestSQLConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.db")
	query := "SELECT password FROM users WHERE username = ? AND enabled = 1"
	sql := func(vals map[string]string) *config.Section {
		vals["query"] = query
		return &config.Section{Name: "sql", Vals: vals}
	}
	a, err := NewSQL(sql(map[string]string{"driver": "sqlite", "database": path}), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := a.(*SQL)
	ctx := context.Background()
	if err := s.InitSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddInitialUser(ctx, "sysop", "pw", "test", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Authenticate(ctx, "sysop", "pw"); err != nil {
		t.Errorf("login: %v", err)
	}
	if s.Warning != "" {
		t.Errorf("warning: %s", s.Warning)
	}
	s.Close()

	for _, c := range []struct {
		sq   map[string]string
		db   map[string]string
		warn string
	}{
		{map[string]string{"driver": "sqlite", "database": path, "dsn": "other.db"}, nil, "dsn is not used"},
		{map[string]string{"driver": "sqlite", "database": path}, map[string]string{"driver": "sqlite", "database": "x.db"}, "[database] is not used"},
		{map[string]string{}, map[string]string{"driver": "sqlite", "database": path}, "move its keys"},
	} {
		a, err := NewSQL(sql(c.sq), section(c.db))
		if err != nil {
			t.Fatal(err)
		}
		a.(*SQL).Close()
		if a.(*SQL).dsn != path || !strings.Contains(a.(*SQL).Warning, c.warn) {
			t.Errorf("%v %v: dsn %s, warning %q", c.sq, c.db, a.(*SQL).dsn, a.(*SQL).Warning)
		}
	}

	// the old form: driver and dsn
	a, err = NewSQL(sql(map[string]string{"driver": "sqlite", "dsn": path}), nil)
	if err != nil || a.(*SQL).dsn != path || a.(*SQL).Warning != "" {
		t.Errorf("old form: %v %+v", err, a)
	}
	a.(*SQL).Close()

	if _, err := NewSQL(sql(map[string]string{}), section(nil)); err == nil || !strings.Contains(err.Error(), "no database") {
		t.Errorf("no database: %v", err)
	}
}

// TestEscapeUserinfo: an old [sql] dsn URL whose password is not
// escaped is read as the sysop meant it
func TestEscapeUserinfo(t *testing.T) {
	u, err := url.Parse(escapeUserinfo("postgres://modem:pa^ss/w#rd@db.example.org/bbs?sslmode=disable"))
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := u.User.Password(); p != "pa^ss/w#rd" || u.Host != "db.example.org" || u.Query().Get("sslmode") != "disable" {
		t.Errorf("%s: %q", u, p)
	}
	if a := "postgres://modem:pa%5Ess@db/bbs"; escapeUserinfo(a) != a {
		t.Errorf("%s changed: %s", a, escapeUserinfo(a))
	}
}
