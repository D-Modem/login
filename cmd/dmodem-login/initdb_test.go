// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/login/internal/auth"
	"github.com/D-Modem/login/internal/config"
)

// TestInitDB: dmodem-login -init-db -init-user -sysop makes the table
// in the database of [database], the user and the [groups] sysops
// entry; a second run changes nothing
func TestInitDB(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "dmodem-login")
	if out, err := runGo("build", "-o", bin, "."); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	dbPath := filepath.Join(dir, "db", "users.db")
	conf := filepath.Join(dir, "c.conf")
	os.WriteFile(conf, []byte(fmt.Sprintf(`; comment kept
[general]
auth = sql
[groups]
sysops = alice ; the first sysop
[database]
driver = sqlite
database = %s
[sql]
query = SELECT password FROM users WHERE username = ? AND enabled = 1
`, dbPath)), 0o640)

	run := func(stdin string, args ...string) (string, error) {
		cmd := exec.Command(bin, append([]string{"-config", conf}, args...)...)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for i, want := range []string{"user sysop: added\n", "user sysop: in the table already"} {
		out, err := run("secret\n", "-init-db", "-init-user", "sysop", "-sysop")
		if err != nil || !strings.Contains(out, "users table: ready") || !strings.Contains(out, want) {
			t.Fatalf("run %d: %v\n%s", i+1, err, out)
		}
	}
	b, _ := os.ReadFile(conf)
	if !strings.Contains(string(b), "sysops = alice sysop ; the first sysop") || !strings.HasPrefix(string(b), "; comment kept") {
		t.Errorf("configuration after -sysop:\n%s", b)
	}
	c, err := config.Parse(conf)
	if err != nil {
		t.Fatal(err)
	}
	a, err := auth.NewSQL(c.Section("sql"), c.Section("database"))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Authenticate(context.Background(), "sysop", "secret"); err != nil {
		t.Errorf("login after -init-db: %v", err)
	}
	if out, err := run("", "-init-user", "x"); err == nil || !strings.Contains(out, "need -init-db") {
		t.Errorf("-init-user alone: %v %s", err, out)
	}
	if out, err := run("", "-init-db"); err != nil || strings.TrimSpace(out) != "users table: ready" {
		t.Errorf("-init-db alone: %v %s", err, out)
	}
}
