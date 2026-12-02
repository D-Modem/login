// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/D-Modem/login/internal/config"
)

// TestCheckRunAs: {user} only for logins by auth = system, to the
// caller's own account; never root or an account below min_uid
func TestCheckRunAs(t *testing.T) {
	cfg := &settings{runAsMinUID: 1000}
	for _, tc := range []struct {
		runAs, auth, user, name string
		uid                     int
		ok                      bool
	}{
		{"{user}", "system", "alice", "alice", 1001, true},
		{"{user}", "upstream:system", "alice", "alice", 1001, true},
		{"{user}", "file", "alice", "alice", 1001, false},
		{"{user}", "sql", "alice", "alice", 1001, false},
		{"{user}", "ldap", "alice", "alice", 1001, false},
		{"{user}", "upstream:sql", "alice", "alice", 1001, false},
		{"{user}", "upstream", "alice", "alice", 1001, false},
		{"{user}", "callerid", "alice", "alice", 1001, false},
		{"{user}", "guest", "guest", "guest", 1001, false},
		{"{user}", "system", "alice", "bob", 1002, false},
		{"{user}", "system", "root", "root", 0, false},
		{"{user}", "system", "daemon", "daemon", 1, false},
		{"bbs", "file", "alice", "bbs", 1500, true},
		{"bbs", "file", "alice", "bbs", 999, false},
		{"root", "system", "alice", "root", 0, false},
	} {
		it := &menuItem{name: "door", runAs: tc.runAs}
		err := cfg.checkRunAs(it, &session{User: tc.user, Auth: tc.auth}, tc.name, tc.uid)
		if (err == nil) != tc.ok {
			t.Errorf("run_as %s auth=%s user=%s -> %s (uid %d): %v, want ok=%v",
				tc.runAs, tc.auth, tc.user, tc.name, tc.uid, err, tc.ok)
		}
	}
	// a lower min_uid lets a lower uid in, but never root
	low := &settings{runAsMinUID: 100}
	if err := low.checkRunAs(&menuItem{runAs: "bbs"}, &session{}, "bbs", 500); err != nil {
		t.Errorf("min_uid 100, uid 500: %v", err)
	}
	if err := low.checkRunAs(&menuItem{runAs: "root"}, &session{}, "root", 0); err == nil {
		t.Error("root with min_uid 100")
	}
}

// TestLoadMinUID: [system] min_uid, 1000 when not set, 1 or more
func TestLoadMinUID(t *testing.T) {
	for v, want := range map[string]int{"": 1000, "500": 500, "1": 1, "0": -1, "-5": -1, "x": -1} {
		vals := map[string]string{}
		if v != "" {
			vals["min_uid"] = v
		}
		n, err := loadMinUID(&config.Section{Name: "system", Vals: vals})
		if want < 0 {
			if err == nil {
				t.Errorf("min_uid %q: accepted (%d)", v, n)
			}
		} else if err != nil || n != want {
			t.Errorf("min_uid %q: %d %v, want %d", v, n, err, want)
		}
	}
}

// TestServerTrustUser: trust_user = yes only on a unix socket that
// others cannot connect to
func TestServerTrustUser(t *testing.T) {
	for _, tc := range []struct {
		vals map[string]string
		ok   bool
	}{
		{map[string]string{"listen": "/run/x.sock", "trust_user": "yes", "socket_mode": "0660"}, true},
		{map[string]string{"listen": "/run/x.sock", "trust_user": "yes", "socket_mode": "0600"}, true},
		{map[string]string{"listen": "/run/x.sock", "trust_user": "yes", "socket_mode": "0666"}, false},
		{map[string]string{"listen": "/run/x.sock", "trust_user": "yes", "socket_mode": "0661"}, false},
		{map[string]string{"listen": "tcp:0.0.0.0:2323", "trust_user": "yes"}, false},
		{map[string]string{"listen": "tcp:127.0.0.1:2323", "trust_user": "yes"}, false},
		{map[string]string{"listen": "tcp:0.0.0.0:2323"}, true},
		{map[string]string{"listen": "/run/x.sock", "socket_mode": "0666"}, true},
	} {
		_, err := loadServer(&config.Section{Name: "server", Vals: tc.vals})
		if (err == nil) != tc.ok {
			t.Errorf("%v: %v, want ok=%v", tc.vals, err, tc.ok)
		}
	}
	// -listen tcp:... after the file: checked again
	srv := &serverSettings{listen: "tcp:0.0.0.0:2323", socketMode: 0o660, trustUser: true}
	if srv.checkTrustUser() == nil {
		t.Error("-listen tcp: with trust_user accepted")
	}
}

// TestDropfileNoFollow: the drop files go in a new 0700 directory under
// dropfile_dir; a name that is there already (a symbolic link too) is
// not written through
func TestDropfileNoFollow(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "doors")
	cfg := &settings{}
	cfg.limits.stateDir = filepath.Join(dir, "state")
	cfg.dropfile, _ = loadDropfile(&config.Section{Name: "dropfile", Vals: map[string]string{}})
	it := &menuItem{name: "d", dropfiles: []string{"DOOR.SYS"}, dropfileDir: base, doorSysLines: 52}
	df, err := writeDropfiles(cfg, it, &session{User: "alice"}, time.Time{}, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(df.dir) != base {
		t.Errorf("directory %s, not under %s", df.dir, base)
	}
	if fi, err := os.Lstat(df.dir); err != nil || fi.Mode().Perm() != 0o700 || !fi.IsDir() {
		t.Errorf("directory mode: %v %v", fi.Mode(), err)
	}
	if fi, err := os.Lstat(df.files[0]); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode: %v %v", fi.Mode(), err)
	}
	df.close()
	if _, err := os.Stat(df.dir); err == nil {
		t.Error("the directory is still there")
	}

	// writeOwnedFile: never through a link, never over a file
	target := filepath.Join(dir, "target")
	os.WriteFile(target, []byte("keep"), 0o644)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := writeOwnedFile(link, []byte("new"), -1, -1); err == nil {
		t.Error("written through a symbolic link")
	}
	if err := writeOwnedFile(target, []byte("new"), -1, -1); err == nil {
		t.Error("written over a file that was there")
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Errorf("target changed: %q", b)
	}
	// a new file, given to the owner it has (fchown to ourselves works
	// without root)
	nf := filepath.Join(dir, "new")
	if err := writeOwnedFile(nf, []byte("data"), os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(nf); err != nil || fi.Mode().Perm() != 0o600 ||
		int(fi.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		t.Errorf("new file: %v %v", fi, err)
	}
}

// TestWritableBy: the warning's words for a dropfile_dir others can write to
func TestWritableBy(t *testing.T) {
	dir := t.TempDir()
	for mode, want := range map[os.FileMode]string{0o755: "", 0o775: "group", 0o757: "others",
		0o777: "group and others", 0o1777: "group and others"} {
		os.Chmod(dir, mode)
		if got := writableBy(dir); got != want {
			t.Errorf("%04o: %q, want %q", mode, got, want)
		}
	}
	if writableBy(filepath.Join(dir, "none")) != "" {
		t.Error("a directory that is not there")
	}
}

// TestRunAsWarning: a {user} run_as without auth = system is told by -check
func TestRunAsWarning(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "c.conf")
	os.WriteFile(filepath.Join(dir, "users"), []byte("alice:{PLAIN}x\n"), 0o600)
	os.WriteFile(conf, []byte("[general]\nauth = file\n[file]\npath = "+filepath.Join(dir, "users")+
		"\n[item shell]\ncommand = sh\nrun_as = {user}\n"), 0o600)
	s, err := loadSettings(conf)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range s.warnings {
		found = found || strings.Contains(w, "run_as")
	}
	if !found {
		t.Errorf("no warning: %q", s.warnings)
	}
}

// TestKeepEnv: a run_as program gets only the variables of keep_env
// (PATH, TERM, the locale and TZ when the item sets none); * keeps all
func TestKeepEnv(t *testing.T) {
	env := []string{"PATH=/usr/bin", "LC_ALL=C", "LD_PRELOAD=x.so", "DMODEM_RATE=1", "SECRET=y", "TERM=ansi"}
	got := strings.Join(keepEnv(env, defaultKeepEnv), " ")
	if got != "PATH=/usr/bin LC_ALL=C TERM=ansi" {
		t.Errorf("default: %s", got)
	}
	if got := strings.Join(keepEnv(env, []string{"DMODEM_*", "SECRET"}), " "); got != "DMODEM_RATE=1 SECRET=y" {
		t.Errorf("DMODEM_* SECRET: %s", got)
	}
	if got := keepEnv(env, []string{"*"}); len(got) != len(env) {
		t.Errorf("*: %v", got)
	}
	if got := keepEnv(env, nil); len(got) != 0 {
		t.Errorf("none: %v", got)
	}
	sec := &config.Section{Vals: map[string]string{"command": "true", "keep_env": "PATH DMODEM_*"}}
	it, err := loadItem("door", sec)
	if err != nil || strings.Join(it.keepEnv, " ") != "PATH DMODEM_*" {
		t.Errorf("keep_env: %v %v", it, err)
	}
}
