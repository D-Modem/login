// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/login/internal/term"
	"golang.org/x/sys/unix"
)

// The call statistics of a user are kept in state_dir/stats/USER.json
// (USER as the usage file names it: in lower case).  The file has the
// totals of each protocol (the calls that used it, the connected seconds
// and the bytes each way) and the last statsKeptCalls calls (the rate, the
// modulation, the bytes and the start and end of each), for the stats
// item to show.  Every call is also added, as one JSON line, to
// state_dir/stats/USER.calls, which is never trimmed: it keeps all the
// calls of the user.  Concurrent calls of a user add to both under the
// lock of the .json file.
//
// A protocol is what carried the caller's bytes for a part of the call:
// "login" for the login and the menu of dmodem-login itself, "ppp" for
// AutoPPP, and for an item its protocol = (by default its mode: telnet,
// rlogin, tcp, handoff, exec).  dmodem-login counts the bytes that go
// through it.  The bytes of a program on the line (mode = exec) do not go
// through it, except under -serve on a pty, where the server counts all
// the bytes of the call; else such a part has bytes_counted = false.

// statsKeptCalls: how many calls of each user the .json file keeps (the
// .calls file keeps them all)
const statsKeptCalls = 5

// protoTotal: the totals of one protocol of a user
type protoTotal struct {
	Calls     int64 `json:"calls"`
	Seconds   int64 `json:"seconds"`
	BytesIn   int64 `json:"bytes_from_caller"`
	BytesOut  int64 `json:"bytes_to_caller"`
	Uncounted int64 `json:"seconds_not_counted"` // seconds whose bytes did not go through dmodem-login
}

// callRecord: one call of a user, as the stats file keeps it
type callRecord struct {
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	Rate         string    `json:"rate"`       // tx/rx bit/s, "" if not known
	Modulation   string    `json:"modulation"` // V.34, V.90...; "" if not known
	Link         string    `json:"link"`       // LAPM/V.42bis...; "" if none or not known
	Protocols    []string  `json:"protocols"`  // in the order the call used them
	BytesIn      int64     `json:"bytes_from_caller"`
	BytesOut     int64     `json:"bytes_to_caller"`
	BytesCounted bool      `json:"bytes_counted"` // false: a part of the call was not counted
}

// userStats: the stats file of a user
type userStats struct {
	User      string                 `json:"user"`
	Protocols map[string]*protoTotal `json:"protocols"`
	Calls     []callRecord           `json:"calls"` // the newest last
}

// statsPath: the stats file of user in dir (state_dir)
func statsPath(dir, user string) string {
	return filepath.Join(dir, "stats", url.PathEscape(usageKey(user))+".json")
}

// callsPath: the file of all the calls of user in dir (state_dir), one
// JSON line each
func callsPath(dir, user string) string {
	return filepath.Join(dir, "stats", url.PathEscape(usageKey(user))+".calls")
}

// appendCall: rec as a line at the end of the file of all the calls of
// user (the caller holds the lock of the user's stats)
func appendCall(dir, user string, rec callRecord) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(callsPath(dir, user), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// readStats: the stats of user; empty stats when there is no file
func readStats(dir, user string) (*userStats, error) {
	b, err := os.ReadFile(statsPath(dir, user))
	if errors.Is(err, os.ErrNotExist) {
		return &userStats{User: user, Protocols: map[string]*protoTotal{}}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseStats(b, user), nil
}

// parseStats: the stats in b; a file that does not parse starts again
// from empty stats
func parseStats(b []byte, user string) *userStats {
	st := &userStats{}
	if len(b) == 0 || json.Unmarshal(b, st) != nil {
		st = &userStats{}
	}
	if st.Protocols == nil {
		st.Protocols = map[string]*protoTotal{}
	}
	st.User = user
	return st
}

// addStats: one call into the stats of user, under a lock: parts are the
// call's protocols, rec the call
func addStats(dir, user string, parts map[string]*protoTotal, rec callRecord) error {
	p := statsPath(dir, user)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	st := parseStats(b, user)
	for name, pt := range parts {
		t := st.Protocols[name]
		if t == nil {
			t = &protoTotal{}
			st.Protocols[name] = t
		}
		t.Calls++
		t.Seconds += pt.Seconds
		t.BytesIn += pt.BytesIn
		t.BytesOut += pt.BytesOut
		t.Uncounted += pt.Uncounted
	}
	if err := appendCall(dir, user, rec); err != nil {
		return err
	}
	st.Calls = append(st.Calls, rec)
	if len(st.Calls) > statsKeptCalls {
		st.Calls = st.Calls[len(st.Calls)-statsKeptCalls:]
	}
	out, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err = f.WriteAt(out, 0)
	return err
}

// byteCounter gives the bytes of the call so far: from the caller, to the
// caller
type byteCounter func() (in, out int64, ok bool)

// callStats: the parts of one call as it goes, for its user's stats
type callStats struct {
	mu       sync.Mutex
	dir      string
	sess     *session
	count    byteCounter
	start    time.Time
	parts    map[string]*protoTotal
	order    []string
	cur      string    // the protocol of the part now
	counted  bool      // whether the bytes of the part now go through count
	since    time.Time // when the part now began
	in       int64     // the counter's bytes when the part now began
	out      int64
	extraIn  int64 // bytes told of the part now (a handoff's server)
	extraOut int64
	counts   bool // whether count sees every byte (the -serve pty)
	missed   bool // whether a part's bytes were not counted
	once     sync.Once
}

// newCallStats: the stats of a call that began at start, the part now in
// proto; count gives the bytes since the start of the call, all says
// whether it sees all of them (else the bytes of exec parts are not
// counted)
func newCallStats(dir string, sess *session, count byteCounter, all bool, start time.Time, proto string) *callStats {
	c := &callStats{dir: dir, sess: sess, count: count, counts: all, start: start,
		parts: map[string]*protoTotal{}, cur: proto, counted: true, since: start}
	// the counter counts from the start of the call: the login's bytes
	// are in the first part
	return c
}

// closePart: the part now into its protocol's totals at now
func (c *callStats) closePart(now time.Time) {
	in, out, ok := c.count()
	p := c.parts[c.cur]
	if p == nil {
		p = &protoTotal{}
		c.parts[c.cur] = p
		c.order = append(c.order, c.cur)
	}
	secs := int64(now.Sub(c.since) / time.Second)
	if secs < 0 {
		secs = 0
	}
	p.Seconds += secs
	if ok {
		p.BytesIn += in - c.in
		p.BytesOut += out - c.out
	}
	p.BytesIn += c.extraIn
	p.BytesOut += c.extraOut
	if !c.counted || !ok {
		p.Uncounted += secs
		c.missed = true
	}
	c.in, c.out, c.since = in, out, now
	c.extraIn, c.extraOut = 0, 0
}

// begin: the part now closed and a part in proto begun; counted: whether
// its bytes go through the counter
func (c *callStats) begin(proto string, counted bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closePart(time.Now())
	c.cur, c.counted = proto, counted
}

// told: bytes of the part now that did not go through the counter, as a
// server told them (a handoff's); counted: whether the part's bytes are
// all known now
func (c *callStats) told(in, out int64, counted bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.extraIn += in
	c.extraOut += out
	c.counted = counted
}

// partCounted: whether the bytes of a part in mode go through the counter
// (not those of a program on the line, nor of a line handed over, but
// for a -serve server's counter, which sees all)
func (c *callStats) partCounted(it *menuItem) bool {
	return c.counts || (it.mode != "exec" && !it.handoff)
}

// done: the call into its user's stats, once (the end of the session, or
// the hangup signal, whichever comes first); nothing without a user
func (c *callStats) done() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		now := time.Now()
		c.closePart(now)
		if c.sess.User == "" || c.sess.Auth == "guest" || !filepath.IsAbs(c.dir) {
			return
		}
		rec := callRecord{Start: c.start, End: now, Rate: c.sess.Rate,
			Modulation: modulationName(c.sess.Modulation), Link: c.sess.Link(),
			Protocols: c.order, BytesCounted: !c.missed}
		for _, name := range c.order {
			rec.BytesIn += c.parts[name].BytesIn
			rec.BytesOut += c.parts[name].BytesOut
		}
		if err := addStats(c.dir, c.sess.User, c.parts, rec); err != nil {
			logf("stats: %v", err)
		}
	})
}

// itemProtocol: the protocol an item's part counts in
func itemProtocol(it *menuItem) string {
	if it.protocol != "" {
		return it.protocol
	}
	if it.handoff {
		return "handoff"
	}
	return it.mode
}

// parentCounter: the byte counter of a -serve session's server, on the
// descriptor in DMODEM_LOGIN_COUNTER_FD (the variable is removed); nil
// when there is none.  The server answers each "?" line with "IN OUT".
func parentCounter() byteCounter {
	v := os.Getenv("DMODEM_LOGIN_COUNTER_FD")
	os.Unsetenv("DMODEM_LOGIN_COUNTER_FD")
	fd, err := strconv.Atoi(v)
	if err != nil || fd < 3 {
		return nil
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil {
		return nil
	}
	// not for the programs that the menu starts
	unix.CloseOnExec(fd)
	// non-blocking, so that the runtime polls it and its deadlines work
	unix.SetNonblock(fd, true)
	f := os.NewFile(uintptr(fd), "counter")
	r := bufio.NewReader(f)
	var mu sync.Mutex
	return func() (int64, int64, bool) {
		mu.Lock()
		defer mu.Unlock()
		f.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := f.Write([]byte("?\n")); err != nil {
			return 0, 0, false
		}
		line, err := r.ReadString('\n')
		if err != nil {
			return 0, 0, false
		}
		var in, out int64
		if _, err := fmt.Sscanf(line, "%d %d", &in, &out); err != nil {
			return 0, 0, false
		}
		return in, out, true
	}
}

// termCounter: the bytes that went through t
func termCounter(t *term.Term) byteCounter {
	return func() (int64, int64, bool) {
		in, out := t.Bytes()
		return in, out, true
	}
}

// answerCounter: the server's side of parentCounter: each line on c gets
// the bytes so far, until c ends
func answerCounter(c io.ReadWriter, in, out func() int64) {
	r := bufio.NewReader(c)
	for {
		if _, err := r.ReadString('\n'); err != nil {
			return
		}
		if _, err := fmt.Fprintf(c, "%d %d\n", in(), out()); err != nil {
			return
		}
	}
}

// humanBytes: n bytes for persons to read: 512 B, 1.5 KB, 12.0 MB
func humanBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1024*1024*1024))
}

// humanDuration: seconds as h:mm:ss
func humanDuration(secs int64) string {
	return fmt.Sprintf("%d:%02d:%02d", secs/3600, secs/60%60, secs%60)
}

// statsText: the caller's stats for the line
func statsText(st *userStats) string {
	var b strings.Builder
	b.WriteString("\r\nYour calls\r\n\r\n")
	if len(st.Protocols) == 0 {
		b.WriteString("  (none yet)\r\n")
		return b.String()
	}
	names := make([]string, 0, len(st.Protocols))
	for n := range st.Protocols {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintf(&b, "  %-10s %6s %10s %10s %10s\r\n", "Protocol", "Calls", "Time", "Received", "Sent")
	for _, n := range names {
		p := st.Protocols[n]
		mark := ""
		if p.Uncounted > 0 {
			mark = " *"
		}
		fmt.Fprintf(&b, "  %-10s %6d %10s %10s %10s%s\r\n", n, p.Calls, humanDuration(p.Seconds),
			humanBytes(p.BytesIn), humanBytes(p.BytesOut), mark)
	}
	b.WriteString("\r\n  Received: from you.  Sent: to you.\r\n")
	b.WriteString("\r\nYour last calls\r\n\r\n")
	for i := len(st.Calls) - 1; i >= 0; i-- {
		c := st.Calls[i]
		conn := c.Rate
		if conn != "" {
			conn += " bit/s"
		}
		if c.Modulation != "" {
			conn = strings.TrimSpace(conn + " " + c.Modulation)
		}
		mark := ""
		if !c.BytesCounted {
			mark = " *"
		}
		fmt.Fprintf(&b, "  %s to %s  %s  %s/%s%s\r\n", c.Start.Local().Format("2006-01-02 15:04"),
			c.End.Local().Format("15:04"), conn, humanBytes(c.BytesIn), humanBytes(c.BytesOut), mark)
	}
	b.WriteString("\r\n  * a part of the time ran a program whose bytes are not counted\r\n")
	return b.String()
}

// statsItem: mode = stats, the caller's own call statistics on the line
func statsItem(t *term.Term, s *settings, sess *session) error {
	st, err := readStats(s.limits.stateDir, sess.User)
	if err != nil {
		logf("stats: %v", err)
		st = &userStats{Protocols: map[string]*protoTotal{}}
	}
	return t.Write(statsText(st))
}
