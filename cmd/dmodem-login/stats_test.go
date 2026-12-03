// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestStatsKeepsLastCalls: the totals of each protocol add up, and only
// the last statsKeptCalls calls are kept, the newest last
func TestStatsKeepsLastCalls(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	for i := 0; i < statsKeptCalls+2; i++ {
		parts := map[string]*protoTotal{
			"login": {Seconds: 10, BytesIn: 5, BytesOut: 50},
			"ppp":   {Seconds: 100, Uncounted: 100},
		}
		rec := callRecord{Start: start.Add(time.Duration(i) * time.Hour), End: start.Add(time.Duration(i)*time.Hour + 110*time.Second),
			Rate: "33600/31200", Modulation: "V.34", Protocols: []string{"login", "ppp"}, BytesIn: 5, BytesOut: 50}
		if err := addStats(dir, "Alice", parts, rec); err != nil {
			t.Fatal(err)
		}
	}
	// ALICE is alice: one account
	st, err := readStats(dir, "ALICE")
	if err != nil {
		t.Fatal(err)
	}
	n := int64(statsKeptCalls + 2)
	if l := st.Protocols["login"]; l == nil || l.Calls != n || l.Seconds != 10*n || l.BytesIn != 5*n || l.BytesOut != 50*n {
		t.Errorf("login: %+v", l)
	}
	if p := st.Protocols["ppp"]; p == nil || p.Calls != n || p.Uncounted != 100*n {
		t.Errorf("ppp: %+v", p)
	}
	if len(st.Calls) != statsKeptCalls || !st.Calls[0].Start.Equal(start.Add(2*time.Hour)) ||
		!st.Calls[statsKeptCalls-1].Start.Equal(start.Add(time.Duration(n-1)*time.Hour)) {
		t.Errorf("calls kept: %+v", st.Calls)
	}
	// every call is in the .calls file, the oldest first
	all, err := os.ReadFile(callsPath(dir, "alice"))
	lines := strings.Split(strings.TrimSpace(string(all)), "\n")
	if err != nil || int64(len(lines)) != n || !strings.Contains(lines[0], `"start":"2026-12-03T20:00:00Z"`) ||
		!strings.Contains(lines[n-1], `"modulation":"V.34"`) {
		t.Errorf("all the calls: %v\n%s", err, all)
	}
	if fi, err := os.Stat(callsPath(dir, "alice")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the calls file: %v %v", fi, err)
	}
	if fi, err := os.Stat(statsPath(dir, "alice")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the file: %v %v", fi, err)
	}
	// a file that does not parse starts again
	os.WriteFile(statsPath(dir, "bob"), []byte("not json"), 0o600)
	if err := addStats(dir, "bob", map[string]*protoTotal{"login": {Seconds: 1}}, callRecord{}); err != nil {
		t.Fatal(err)
	}
	if st, _ := readStats(dir, "bob"); st.Protocols["login"] == nil || len(st.Calls) != 1 {
		t.Errorf("bob: %+v", st)
	}
	// no file yet: nothing
	if st, err := readStats(dir, "carol"); err != nil || len(st.Protocols) != 0 || len(st.Calls) != 0 {
		t.Errorf("carol: %+v %v", st, err)
	}
}

// TestStatsConcurrent: calls of one user at once all count
func TestStatsConcurrent(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := addStats(dir, "alice", map[string]*protoTotal{"telnet": {Seconds: 1, BytesIn: 1}}, callRecord{}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	st, _ := readStats(dir, "alice")
	if p := st.Protocols["telnet"]; p == nil || p.Calls != 20 || p.BytesIn != 20 {
		t.Errorf("telnet: %+v", p)
	}
}

// TestCallStatsParts: a call's parts by protocol, the bytes of each from
// the counter and what a server told, the parts not counted marked
func TestCallStatsParts(t *testing.T) {
	dir := t.TempDir()
	var in, out int64
	count := func() (int64, int64, bool) { return in, out, true }
	sess := &session{User: "alice", Auth: "file", Rate: "33600/33600", Modulation: "V34",
		Protocol: "LAPM", Compression: "V42bis"}
	c := newCallStats(dir, sess, count, false, time.Now().Add(-time.Minute), "login")
	in, out = 10, 100
	c.begin("telnet", c.partCounted(&menuItem{mode: "telnet"}))
	in, out = 30, 400
	c.begin("login", true)
	c.begin("handoff", c.partCounted(&menuItem{mode: "tcp", handoff: true}))
	c.told(7, 70, true)
	c.begin("login", true)
	c.begin("exec", c.partCounted(&menuItem{mode: "exec"}))
	c.begin("login", true)
	in, out = 31, 420
	c.done()
	c.done() // once
	st, _ := readStats(dir, "alice")
	want := map[string][2]int64{"login": {11, 120}, "telnet": {20, 300}, "handoff": {7, 70}, "exec": {0, 0}}
	for name, w := range want {
		p := st.Protocols[name]
		if p == nil || p.Calls != 1 || p.BytesIn != w[0] || p.BytesOut != w[1] {
			t.Errorf("%s: %+v, want %v", name, p, w)
		}
	}
	if len(st.Calls) != 1 {
		t.Fatalf("calls: %+v", st.Calls)
	}
	rec := st.Calls[0]
	if rec.BytesIn != 38 || rec.BytesOut != 490 || rec.Modulation != "V.34" || rec.Link != "LAPM/V.42bis" ||
		rec.Rate != "33600/33600" || strings.Join(rec.Protocols, " ") != "login telnet handoff exec" ||
		rec.Start.Sub(rec.End) > -time.Minute {
		t.Errorf("the call: %+v", rec)
	}
	// a server's counter sees the bytes of exec too
	c = newCallStats(dir, sess, count, true, time.Now(), "login")
	if !c.partCounted(&menuItem{mode: "exec"}) {
		t.Error("exec not counted under -serve")
	}
	// no user, a guest: nothing kept
	for _, s := range []*session{{}, {User: "guest", Auth: "guest"}} {
		newCallStats(dir, s, count, false, time.Now(), "login").done()
	}
	if _, err := os.Stat(statsPath(dir, "guest")); err == nil {
		t.Error("a guest's statistics kept")
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "stats")); len(entries) != 2 {
		t.Errorf("stats files: %v", entries)
	}
}

// TestReadTrailer: what a server tells at the end of a handoff
func TestReadTrailer(t *testing.T) {
	for _, c := range []struct {
		in       string
		wantIn   int64
		wantOut  int64
		wantTold bool
	}{
		{"BYTES_FROM_CALLER=12\nBYTES_TO_CALLER=3400\n", 12, 3400, true},
		{"x\r\nbytes_to_caller = 5\r\nBYTES_FROM_CALLER=6\r\n", 6, 5, true},
		{"BYTES_FROM_CALLER=12\n", 0, 0, false},
		{"BYTES_FROM_CALLER=-1\nBYTES_TO_CALLER=1\n", 0, 0, false},
		{"", 0, 0, false},
		{strings.Repeat("x", 5000) + "\nBYTES_FROM_CALLER=1\nBYTES_TO_CALLER=1\n", 0, 0, false},
	} {
		in, out, told := readTrailer(strings.NewReader(c.in))
		if in != c.wantIn || out != c.wantOut || told != c.wantTold {
			t.Errorf("%.40q: %d %d %v", c.in, in, out, told)
		}
	}
}

// TestStatsLine: on a line, the call counts in the user's statistics and a
// mode = stats item shows them
func TestStatsLine(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "dmodem-login")
	if out, err := runGo("build", "-o", bin, "."); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	users := filepath.Join(dir, "users")
	os.WriteFile(users, []byte("alice:{PLAIN}secret\n"), 0o600)
	conf := filepath.Join(dir, "c.conf")
	state := filepath.Join(dir, "state")
	os.WriteFile(conf, []byte(fmt.Sprintf(`
[general]
log = none
auth = file
state_dir = %s
[file]
path = %s
[item echo]
key = E
command = echo hello
after = menu
protocol = shell
[item stats]
key = S
mode = stats
`, state, users)), 0o600)
	for call := 1; call <= 2; call++ {
		c, cmd := callAs(t, bin, conf, "DMODEM_RATE=26400/24000", "DMODEM_MODULATION=V34")
		c.expect("login: ")
		c.send("alice\r")
		c.expect("Password: ")
		c.send("secret\r")
		c.expect("Selection: ")
		c.send("e\r")
		c.expect("hello")
		c.expect("Selection: ")
		c.send("s\r")
		got := c.expect("Selection: ")
		if call == 2 && (!strings.Contains(got, "shell") || !strings.Contains(got, "26400/24000 bit/s V.34") ||
			!strings.Contains(got, "login ")) {
			t.Errorf("the statistics on the line:\n%s", got)
		}
		c.send("g\r")
		waitExit(t, cmd)
	}
	st, err := readStats(state, "alice")
	if err != nil || len(st.Calls) != 2 || st.Protocols["shell"] == nil || st.Protocols["shell"].Calls != 2 ||
		st.Protocols["shell"].Uncounted == 0 && st.Protocols["shell"].Seconds > 0 || st.Protocols["login"].BytesOut == 0 {
		t.Errorf("alice: %+v %v", st, err)
	}
}

// TestServeStats: under -serve on a pty, the server counts every byte of
// the call, those of a program on the line too
func TestServeStats(t *testing.T) {
	if _, _, err := openPty(); err != nil {
		t.Skip("no pty:", err)
	}
	dir := t.TempDir()
	sock := filepath.Join(dir, "menu.sock")
	state := filepath.Join(dir, "state")
	os.WriteFile(filepath.Join(dir, "users"), []byte("alice:{PLAIN}secret\n"), 0o600)
	conf := filepath.Join(dir, "server.conf")
	os.WriteFile(conf, []byte(fmt.Sprintf(`
[general]
log = %s
auth = file
fail_delay = 0
state_dir = %s
[file]
path = %s
[server]
listen = %s
[item big]
key = B
command = head -c 5000 /dev/zero | tr '\0' x; echo
after = menu
`, filepath.Join(dir, "server.log"), state, filepath.Join(dir, "users"), sock)), 0o600)
	startServe(t, dir, conf, sock)
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write([]byte("DMODEM_RATE=50666/31200\nDMODEM_MODULATION=V90\nDMODEM_PROTOCOL=LAPM\nDMODEM_COMPRESSION=V44\n\n"))
	c := newCaller(t, conn)
	c.expect("login: ")
	c.send("alice\r")
	c.expect("Password: ")
	c.send("secret\r")
	c.expect("Selection: ")
	c.send("b\r")
	c.expect(strings.Repeat("x", 5000))
	c.expect("Selection: ")
	c.send("g\r")
	c.expect("Goodbye")
	var st *userStats
	for until := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		st, _ = readStats(state, "alice")
		if len(st.Calls) == 1 || time.Now().After(until) {
			break
		}
	}
	e := st.Protocols["exec"]
	if len(st.Calls) != 1 || e == nil || e.BytesOut < 5000 || e.Uncounted != 0 {
		t.Fatalf("alice: %+v %+v", st, e)
	}
	call := st.Calls[0]
	if !call.BytesCounted || call.BytesOut < 5000 || call.BytesIn < len64("alice\rsecret\rb\rg\r") ||
		call.Modulation != "V.90" || call.Link != "LAPM/V.44" || call.Rate != "50666/31200" {
		t.Errorf("the call: %+v", call)
	}
}

// len64: the length of s as an int64
func len64(s string) int64 { return int64(len(s)) }
