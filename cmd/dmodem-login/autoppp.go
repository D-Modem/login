// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/D-Modem/login/authd"
	"github.com/D-Modem/login/internal/auth"
	"github.com/D-Modem/login/internal/config"
	"github.com/D-Modem/login/internal/term"
	"golang.org/x/sys/unix"
)

// AutoPPP: a caller's dialer that starts PPP at once (Windows' Dial-Up
// Networking and most others) sends a PPP frame where the login prompt
// wants a name.  dmodem-login sees it, and hands the line to pppd (the
// [autoppp] command), whose dmodem-login.so plugin asks for the PAP login
// on an auth socket of this call's own ({auth_socket}): the backends
// check it as at the prompt, then the access rules of [autoppp] item, then
// the time limits, whose time left becomes pppd's maxconnect.

// errAutoPPP: a PPP frame came instead of a name
var errAutoPPP = errors.New("PPP frame at the login prompt")

// autopppSettings: [autoppp]
type autopppSettings struct {
	enabled bool
	command string
	item    string // whose access rules a PPP login must pass ("": none)
}

// loadAutoPPP: [autoppp]; enabled needs a command
func loadAutoPPP(sec *config.Section) (autopppSettings, error) {
	var err error
	a := autopppSettings{command: sec.Get("command", ""), item: sec.Get("item", "")}
	if a.enabled, err = sec.Bool("enabled", false); err != nil {
		return a, err
	}
	if a.enabled && a.command == "" {
		return a, fmt.Errorf("[autoppp] enabled needs a command (pppd)")
	}
	return a, nil
}

// sniffPPP: at the login prompt, whether a PPP frame comes; what is not
// one is put back for the name
func sniffPPP(t *term.Term, deadline time.Time) (bool, error) {
	c, err := t.ReadOne(time.Until(deadline))
	if err != nil {
		return false, err
	}
	got := []byte{c}
	if c == 0x7E {
		// the rest of the frame's start, which follows at once
		for len(got) < 3 {
			c, err := t.ReadOne(time.Second)
			if err != nil {
				break
			}
			got = append(got, c)
		}
		if term.IsPPPFrame(got) {
			return true, nil
		}
	}
	t.Unread(got...)
	return false, nil
}

// pppAuth: the auth socket of a call's pppd, until close
type pppAuth struct {
	s     *settings
	sess  *session
	dir   string
	ln    net.Listener
	mu    sync.Mutex
	fails int
	lim   *limiter      // set by the login
	login chan struct{} // closed by the login
	stats *callStats    // the call's statistics, recorded at the end
}

// startPPPAuth: the socket, in a directory of its own
func startPPPAuth(s *settings, sess *session) (*pppAuth, error) {
	dir, err := os.MkdirTemp("", "dmodem-login-ppp-")
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", filepath.Join(dir, "auth.sock"))
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	a := &pppAuth{s: s, sess: sess, dir: dir, ln: ln, login: make(chan struct{})}
	go a.serve()
	return a, nil
}

// path: the auth socket's path, for {auth_socket}
func (a *pppAuth) path() string { return filepath.Join(a.dir, "auth.sock") }

// close: the socket closed and its directory removed
func (a *pppAuth) close() {
	a.ln.Close()
	os.RemoveAll(a.dir)
}

// serve: each connection to the socket answered, until close
func (a *pppAuth) serve() {
	for {
		conn, err := a.ln.Accept()
		if err != nil {
			return
		}
		go a.answer(conn)
	}
}

// pppReply: the auth socket's answer to the plugin
type pppReply struct {
	OK          bool   `json:"ok"`
	Auth        string `json:"auth,omitempty"`
	SecondsLeft int    `json:"seconds_left"` // -1: no limit
	Error       string `json:"error,omitempty"`
}

// answer one PAP login: the backends, the [autoppp] item's rules, the
// time limits; one login a call, attempts tries
func (a *pppAuth) answer(conn net.Conn) {
	defer conn.Close()
	reply := func(r pppReply) {
		b, _ := json.Marshal(r)
		conn.Write(append(b, '\n'))
	}
	conn.SetDeadline(time.Now().Add(time.Minute))
	line, err := bufio.NewReaderSize(io.LimitReader(conn, authd.MaxRequest), authd.MaxRequest).ReadSlice('\n')
	var req authd.Request
	if err != nil || json.Unmarshal(line, &req) != nil || req.User == "" {
		reply(pppReply{Error: "bad request"})
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, sess := a.s, a.sess
	if a.lim != nil {
		reply(pppReply{Error: "logged in already"})
		return
	}
	if a.fails >= s.attempts {
		reply(pppReply{Error: "too many attempts"})
		return
	}
	var via string
	if s.userPattern.MatchString(req.User) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		via, err = auth.Authenticate(ctx, s.backends, req.User, req.Password, logf)
		cancel()
	} else {
		auth.Burn(req.Password)
		err = auth.ErrNoUser
	}
	if err != nil {
		a.fails++
		logf("failed PPP login user=%s (%v) %v", auth.LogName(req.User, err), err, sess)
		time.Sleep(s.failDelay)
		reply(pppReply{Error: "denied"})
		return
	}
	sess.User, sess.Password, sess.Auth = req.User, req.Password, via
	if name := s.autoppp.item; name != "" {
		if it := s.selects(strings.ToUpper(name)); it == nil || !s.allows(it, sess) {
			a.fails++
			logf("PPP login user=%s: not allowed [item %s] %v", req.User, name, sess)
			sess.User, sess.Password, sess.Auth = "", "", ""
			time.Sleep(s.failDelay)
			reply(pppReply{Error: "denied"})
			return
		}
	}
	lim, err := newLimiter(s, sess, time.Now())
	if err != nil {
		logf("PPP login user=%s: no time left today", req.User)
		sess.User, sess.Password, sess.Auth = "", "", ""
		reply(pppReply{Error: "no time left"})
		return
	}
	a.lim = lim
	st := a.stats
	setAtExit(func() { lim.done(); st.done() })
	if s.hasCallers() {
		if err := recordCaller(s.limits.stateDir, sess, time.Now()); err != nil {
			logf("callers: %v", err)
		}
	}
	logf("login user=%s auth=%s via PPP %v", sess.User, via, sess)
	secs := -1
	if left, ok := lim.left(time.Now()); ok {
		secs = int(left / time.Second)
	}
	close(a.login)
	reply(pppReply{OK: true, Auth: via, SecondsLeft: secs})
}

// autoPPP: the [autoppp] command on the line, with the call's auth
// socket, until it ends; the exit status
func autoPPP(t *term.Term, s *settings, sess *session) int {
	logf("PPP frame at the login prompt: %s %v", s.autoppp.command, sess)
	a, err := startPPPAuth(s, sess)
	if err != nil {
		logf("autoppp: %v", err)
		return 1
	}
	defer a.close()

	v := sess.vars(false)
	v["auth_socket"] = a.path()
	env := make([]string, 0, 32)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "MODEM_") {
			env = append(env, e)
		}
	}
	env = append(env, sess.environ(false)...)
	// the caller's address, from [ppp_pool]: taken before the login (pppd
	// needs it on its command line), given back when pppd ends
	lease, err := leaseFor(s, s.autoppp.command, "")
	if err != nil {
		logf("autoppp: ppp_pool: %v %v", err, sess)
		return 1
	}
	if lease != nil {
		defer lease.close()
		env = lease.add(v, env)
		logf("autoppp: %s for the caller %v", lease.remote, sess)
	}
	cmd := exec.Command("/bin/sh", "-c", config.Expand(s.autoppp.command, v, shellQuote))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stdout
	env = append(env, "DMODEM_LOGIN_AUTH_SOCKET="+a.path())
	cmd.Env = env
	before := t.SetMode("raw")
	defer t.RestoreMode(before)
	// the call's statistics: the prompt in login, then pppd in ppp (its
	// bytes counted only by a -serve server); kept once a user logs in
	st := newCallStats(s.limits.stateDir, sess, callCounter(t), serveCounter != nil, sess.Connected, "login")
	a.mu.Lock()
	a.stats = st
	a.mu.Unlock()
	st.begin("ppp", serveCounter != nil)
	if err := cmd.Start(); err != nil {
		logf("autoppp: %v", err)
		return 1
	}
	running(cmd.Process)

	// once logged in: the time limit (pppd's maxconnect ends the link
	// then; a hangup soon after, should it not)
	done := make(chan struct{})
	go func() {
		select {
		case <-a.login:
		case <-done:
			return
		}
		if a.lim.deadline.IsZero() {
			return
		}
		select {
		case <-time.After(time.Until(a.lim.deadline) + 10*time.Second):
			logf("autoppp user=%s: time limit", sess.User)
			cmd.Process.Signal(syscall.SIGHUP)
			time.AfterFunc(10*time.Second, func() { cmd.Process.Kill() })
		case <-done:
		}
	}()
	err = cmd.Wait()
	close(done)
	running(nil)
	unix.IoctlSetPointerInt(t.In, unix.TIOCSPGRP, unix.Getpgrp())
	a.mu.Lock()
	lim := a.lim
	a.mu.Unlock()
	if lim != nil {
		lim.done()
		st.done()
		logf("logout user=%s: PPP ended (%v)", sess.User, describe(err))
	} else {
		logf("PPP ended without a login (%v) %v", describe(err), sess)
	}
	return 0
}
