// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/D-Modem/login/internal/config"
	"github.com/go-sql-driver/mysql"
)

// DatabaseKeys: the connection's keys in [sql], in the order of the
// sample
var DatabaseKeys = []string{"driver", "host", "port", "socket", "username", "password", "database", "options"}

// sqlConn: a database given by its parts, as [sql] gives them.
// Each part is as the sysop typed it: dsn escapes what the driver needs
// escaped, so any character can be in the password.
type sqlConn struct {
	driver   string // sqlite, postgres, mysql or mariadb
	host     string // a name or address, with ":port" or not
	port     string // the port, if host has none
	socket   string // a unix socket (postgres: its directory)
	user     string
	password string
	database string // the database's name; sqlite: the file's path
	options  string // more of the driver's options: key=value, by spaces or &
}

// connFromSection: the connection's parts in a section ([sql], or the
// older [database])
func connFromSection(s *config.Section) sqlConn {
	return sqlConn{driver: s.Get("driver", ""), host: s.Get("host", ""), port: s.Get("port", ""),
		socket: s.Get("socket", ""), user: s.Get("username", ""), password: s.Get("password", ""),
		database: s.Get("database", ""), options: s.Get("options", "")}
}

// hasAny: whether the section sets any key of the connection
func hasAny(s *config.Section) bool {
	return s.Has("driver") || hasConn(s)
}

// hasConn: whether the section sets a key of the connection other than
// driver (which the old form, driver and dsn, also has)
func hasConn(s *config.Section) bool {
	for _, k := range DatabaseKeys[1:] {
		if s.Has(k) {
			return true
		}
	}
	return false
}

// dsn: the driver (as sql.Open names it) and the DSN for the parts:
// a key=value string for postgres (lib/pq), go-sql-driver's DSN for
// mysql and mariadb, the file's path for sqlite.  Every part is
// quoted or escaped as its driver reads it.
func (c sqlConn) dsn() (driver, dsn string, err error) {
	name := strings.ToLower(strings.TrimSpace(c.driver))
	if driver = sqlDrivers[name]; driver == "" {
		return "", "", fmt.Errorf("driver: %q (sqlite, postgres, mysql or mariadb)", c.driver)
	}
	if c.database == "" {
		if driver == "sqlite" {
			return "", "", errors.New("database: the SQLite file's path, for example /var/lib/dmodem-login/users.db")
		}
		return "", "", errors.New("database: the name of the database on the server")
	}
	opts, err := parseOptions(c.options)
	if err != nil {
		return "", "", err
	}
	if driver == "sqlite" {
		if c.host != "" || c.port != "" || c.socket != "" || c.user != "" || c.password != "" {
			return "", "", errors.New("sqlite: a file has no host, port, socket, username or password (set database to its path)")
		}
		if len(opts) == 0 {
			return driver, c.database, nil
		}
		q := url.Values{}
		for _, o := range opts {
			q.Add(o[0], o[1])
		}
		return driver, "file:" + c.database + "?" + q.Encode(), nil
	}
	host, port, socket := c.host, c.port, c.socket
	if strings.HasPrefix(host, "/") { // a socket given as the host
		if socket != "" {
			return "", "", errors.New("host and socket: set one of them")
		}
		socket, host = host, ""
	}
	if host != "" && socket != "" {
		return "", "", errors.New("host and socket: set one of them")
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		if port != "" && port != p {
			return "", "", fmt.Errorf("host %s and port %s: two ports", c.host, port)
		}
		host, port = h, p
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if driver == "postgres" {
		return driver, c.postgresDSN(host, port, socket, opts), nil
	}
	dsn, err = c.mysqlDSN(host, port, socket, opts)
	return driver, dsn, err
}

// postgresDSN: lib/pq's key=value form, each value in quotes with its
// quotes and backslashes escaped
func (c sqlConn) postgresDSN(host, port, socket string, opts [][2]string) string {
	if socket != "" {
		host = socket
	}
	if host == "" {
		host = "localhost"
	}
	kv := [][2]string{{"host", host}}
	if port != "" {
		kv = append(kv, [2]string{"port", port})
	}
	if c.user != "" {
		kv = append(kv, [2]string{"user", c.user})
	}
	if c.password != "" {
		kv = append(kv, [2]string{"password", c.password})
	}
	kv = append(kv, [2]string{"dbname", c.database})
	kv = append(kv, opts...)
	var parts []string
	for _, p := range kv {
		v := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(p[1])
		parts = append(parts, p[0]+"='"+v+"'")
	}
	return strings.Join(parts, " ")
}

// mysqlDSN: go-sql-driver's DSN, tcp(host:port) or unix(socket)
func (c sqlConn) mysqlDSN(host, port, socket string, opts [][2]string) (string, error) {
	if strings.Contains(c.user, ":") {
		return "", errors.New("username: MySQL's may not have a colon")
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = c.user, c.password, c.database
	if socket != "" {
		cfg.Net, cfg.Addr = "unix", socket
	} else {
		if host == "" {
			host = "localhost"
		}
		if port == "" {
			port = "3306"
		}
		cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(host, port)
	}
	for _, o := range opts {
		if cfg.Params == nil {
			cfg.Params = map[string]string{}
		}
		cfg.Params[o[0]] = o[1]
	}
	dsn := cfg.FormatDSN()
	if _, err := mysql.ParseDSN(dsn); err != nil {
		return "", fmt.Errorf("options: %w", err)
	}
	return dsn, nil
}

// parseOptions: key=value pairs, by spaces or &
func parseOptions(s string) ([][2]string, error) {
	var out [][2]string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '\t' || r == '&' }) {
		k, v, ok := strings.Cut(f, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("options: %q is not key=value", f)
		}
		out = append(out, [2]string{k, v})
	}
	return out, nil
}

// escapeUserinfo: an old [sql] dsn of the URL form (postgres://user:
// password@host/db) whose user or password has characters a URL must
// escape (^ % # / ? and others), with them escaped, so the sysop does
// not have to.  A URL that parses as it is, or one with no user, is not
// changed.  The user and password end at the last @.
func escapeUserinfo(addr string) string {
	scheme, rest, ok := strings.Cut(addr, "://")
	if !ok {
		return addr
	}
	if _, err := url.Parse(addr); err == nil {
		return addr
	}
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return addr
	}
	user, pass, hasPass := strings.Cut(rest[:at], ":")
	user, pass = unescapeLoose(user), unescapeLoose(pass)
	ui := url.User(user)
	if hasPass {
		ui = url.UserPassword(user, pass)
	}
	return scheme + "://" + ui.String() + "@" + rest[at+1:]
}

// unescapeLoose: s with its whole %XX escapes undone; a % that starts
// none is kept as a %
func unescapeLoose(s string) string {
	if v, err := url.PathUnescape(s); err == nil {
		return v
	}
	return s
}
