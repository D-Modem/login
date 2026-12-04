// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

// dmodem-login: the login and menu of a dial-up line.  app_dmodem (or any
// getty) runs it on the caller's line once the modems are connected; it
// asks for a user name and password, checks them with a text file, LDAP
// or an SQL database, and offers a menu (a BBS, PPP, a shell...) whose
// selection it starts with the caller's credentials and the call's
// details: dialed number, rate, caller ID and the time of the connection.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/syslog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/D-Modem/login/internal/auth"
	"github.com/D-Modem/login/internal/config"
	"github.com/D-Modem/login/internal/term"
	"golang.org/x/crypto/bcrypt"
	xterm "golang.org/x/term"
)

var logger = log.New(io.Discard, "", 0)

// logf: a line in the log ([general] log)
func logf(format string, args ...any) { logger.Printf(format, args...) }

// main: the flags; then -hash, -check, -authd, -ldapd or -serve, or a call on
// stdin and stdout
func main() {
	config := flag.String("config", "/etc/asterisk/dmodem-login.conf", "the configuration `file`")
	rate := flag.String("rate", os.Getenv("DMODEM_RATE"), "the connect `rate`, tx/rx bit/s (default $DMODEM_RATE)")
	dialed := flag.String("dialed", os.Getenv("DMODEM_DIALED"), "the dialed `number` (default $DMODEM_DIALED)")
	callerID := flag.String("callerid", os.Getenv("DMODEM_CALLERID"), "the caller's `number` (default $DMODEM_CALLERID)")
	check := flag.Bool("check", false, "check the configuration and exit")
	hash := flag.Bool("hash", false, "read a password, print its bcrypt hash for the users file and exit")
	serveFlag := flag.Bool("serve", false, "serve sessions on the [server] listen socket")
	listenAt := flag.String("listen", "", "with -serve: listen on this unix socket `path` (or tcp:host:port) instead of [server] listen")
	upstreamFlag := flag.Bool("upstream", false, "a session of -serve with trust_user (internal)")
	authdFlag := flag.Bool("authd", false, "answer the [authd] auth socket alone (with -serve it is answered too)")
	ldapdFlag := flag.Bool("ldapd", false, "answer the [ldapd] LDAP provider alone (with -serve it is answered too)")
	setupFlag := flag.Bool("setup", false, "change the configuration on a full screen (the sysop's setup)")
	initDB := flag.Bool("init-db", false, "make the users table in the [sql] database if it is not there (the BBS's: check that it is there), and exit")
	initUser := flag.String("init-user", "", "with -init-db: add this `user` (a password is read) if the table does not have it")
	initSysop := flag.Bool("sysop", false, "with -init-user: also add the user to [groups] sysops in the configuration file (and make a BBS user a sysop)")
	flag.Parse()

	if *hash {
		os.Exit(printHash())
	}
	if *initDB || *initUser != "" || *initSysop {
		os.Exit(runInitDB(*config, *initDB, *initUser, *initSysop))
	}
	if *setupFlag {
		// before the file is loaded: the setup is how one that does not
		// load is put right
		if s, err := loadSettings(*config); err == nil {
			openLog(s.log)
		}
		os.Exit(runSetupLocal(*config))
	}
	s, err := loadSettings(*config)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dmodem-login:", err)
		os.Exit(2)
	}
	if *check {
		for _, w := range s.warnings {
			fmt.Printf("%s: warning: %s\n", *config, w)
		}
		fmt.Printf("%s: %d menu items, auth %s\n", *config, len(s.items), strings.Join(s.auth, ", "))
		return
	}
	if err := openLog(s.log); err != nil {
		fmt.Fprintln(os.Stderr, "dmodem-login: log:", err)
	}
	for _, w := range s.warnings {
		logf("configuration: warning: %s", w)
	}
	if *authdFlag {
		os.Exit(runAuthd(s))
	}
	if *ldapdFlag {
		os.Exit(runLdapd(s))
	}
	if *serveFlag {
		if *listenAt != "" {
			s.server.listen = *listenAt
			if err := s.server.checkTrustUser(); err != nil {
				fmt.Fprintf(os.Stderr, "dmodem-login: -listen: %v\n", err)
				os.Exit(2)
			}
		}
		os.Exit(serve(s, *config))
	}
	handleSignals()
	serveCounter = parentCounter()
	connected := time.Now()
	if e, err := strconv.ParseInt(os.Getenv("DMODEM_CONNECTED"), 10, 64); err == nil && e > 0 {
		connected = time.Unix(e, 0)
	}
	sess := newSession(*rate, *dialed, *callerID, connected)
	if upstream(sess, *upstreamFlag) && !s.userPattern.MatchString(sess.User) {
		logf("upstream user %q: not a name we take", sess.User)
		sess.User, sess.Password, sess.Auth = "", "", ""
	}
	t := term.New(os.Stdin, os.Stdout)
	code := run(t, s, sess)
	t.Close()
	os.Exit(code)
}

// serveCounter: the byte counter of the -serve server that runs this
// session on a pty (nil: none, the bytes are counted on the line here)
var serveCounter byteCounter

// callCounter: the counter of the call's bytes: the server's, else the
// bytes that go through t
func callCounter(t *term.Term) byteCounter {
	if serveCounter != nil {
		return serveCounter
	}
	return termCounter(t)
}

// terminated: SIGTERM or SIGHUP came
var terminated atomic.Bool

// handleSignals: a hangup (SIGHUP, SIGTERM) passed to the selection
// running, or the end of dmodem-login; ^C and ^\ dropped
func handleSignals() {
	// a selection on a cooked line gets ^C and ^\ from the terminal, and
	// so would we: caught (not ignored, which the selection would inherit)
	// and dropped.  A shell that took the terminal for a job of its own
	// gives it back while we are in the background: no stop for that
	signal.Ignore(syscall.SIGTTOU)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	go func() {
		for sig := range ch {
			if sig == syscall.SIGINT || sig == syscall.SIGQUIT {
				continue
			}
			terminated.Store(true)
			childMu.Lock()
			p := child
			childMu.Unlock()
			if p == nil {
				logf("%v: hung up", sig)
				runAtExit()
				os.Exit(1)
			}
			// the program ends, its session file is removed, then us
			p.Signal(sig)
		}
	}()
}

// openLog: the log: none, syslog, or a file
func openLog(dest string) error {
	switch dest {
	case "", "none":
		return nil
	case "syslog":
		w, err := syslog.New(syslog.LOG_AUTH|syslog.LOG_INFO, "dmodem-login")
		if err != nil {
			return err
		}
		logger = log.New(w, "", 0)
	default:
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
		if err != nil {
			return err
		}
		logger = log.New(f, fmt.Sprintf("dmodem-login[%d]: ", os.Getpid()), log.LstdFlags)
	}
	return nil
}

// printHash: -hash: a password read (without echo on a terminal) and
// its bcrypt hash printed; the exit status
func printHash() int {
	pw, err := readPassword("Password: ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "dmodem-login:", err)
		return 1
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dmodem-login:", err)
		return 1
	}
	fmt.Println(string(h))
	return 0
}

// readPassword: prompt on stderr, then a password from stdin: without
// echo on a terminal, else the first line
func readPassword(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if xterm.IsTerminal(int(os.Stdin.Fd())) {
		pw, err := xterm.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return string(pw), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err == io.EOF && line != "" {
		err = nil
	}
	return strings.TrimRight(line, "\r\n"), err
}

// the call: who and where from, for the log
func (s *session) String() string {
	return fmt.Sprintf("callerid=%q dialed=%q rate=%q channel=%q", s.CallerID, s.Dialed, s.Rate, s.Channel)
}

// run the login and the menu: the exit status
func run(t *term.Term, s *settings, sess *session) int {
	logf("connect %v", sess)
	if sess.Modulation != "" || sess.Protocol != "" {
		logf("connection modulation=%s protocol=%s compression=%s %v", sess.Modulation, sess.Protocol, sess.Compression, sess)
	}
	if !s.callerAllowed(sess.CallerID) {
		logf("refused by caller ID %v", sess)
		t.Write(s.callerID.denyMessage)
		return 1
	}
	// what the terminal is, before anything is written for it
	if err := detectTerminal(t, s, sess); err != nil {
		logf("no login: %v (%v)", err, sess)
		return 1
	}
	if sess.Terminal != "" {
		logf("terminal %s %v", sess.describeTerminal(), sess)
	}
	if t.Write(config.Expand(s.banner, sess.vars(false), nil)) != nil {
		return 1
	}
	// the connect rate, the modulation and the link, as BBSs greeted
	// their callers (not when the rate is not known: no "Connected at ."
	// on a getty without -rate)
	if s.connectMessage != "" && sess.Speed() != "" {
		t.Write(config.Expand(s.connectMessage, sess.vars(false), nil))
	}
	rule := s.numberRule(sess.CallerID)
	switch {
	case sess.User != "":
		// an upstream menu logged the caller in
		logf("login user=%s auth=%s %v", sess.User, sess.Auth, sess)
	case rule != nil && rule.user != "":
		// the caller's number logs them in: [number ...] user
		sess.User, sess.Auth = rule.user, "callerid"
		logf("login user=%s auth=callerid %v", sess.User, sess)
	default:
		err := login(t, s, sess)
		if errors.Is(err, errAutoPPP) {
			return autoPPP(t, s, sess)
		}
		var aol errAOL
		if errors.As(err, &aol) {
			return aolCall(t, s, sess, aol.network)
		}
		if err != nil {
			if !errors.Is(err, term.ErrHangup) {
				t.Write("\r\n")
			}
			logf("no login: %v (%v)", err, sess)
			return 1
		}
	}

	lim, err := newLimiter(s, sess, time.Now())
	if err != nil {
		logf("user=%s: no time left today", sess.User)
		t.Write("\r\nYou have used your time for today.  Call again tomorrow.\r\n")
		return 0
	}
	sess.stats = newCallStats(s.limits.stateDir, sess, callCounter(t), serveCounter != nil, sess.Connected, "login")
	setAtExit(func() { lim.done(); sess.stats.done() })
	defer lim.done()
	defer sess.stats.done()
	if s.hasCallers() {
		if err := recordCaller(s.limits.stateDir, sess, time.Now()); err != nil {
			logf("callers: %v", err)
		}
	}
	lim.mark(sess, time.Now())

	desk := deskFor(t, s, sess)
	m := motd(s, sess)
	if desk == nil || strings.Contains(m, "\x1b") {
		// the full screen has the welcome in its window, and a motd of
		// plain text in a box; one with ANSI's colors is shown as it is
		t.Write(config.Expand(s.welcome, sess.vars(false), nil))
		t.Write(m)
		if desk != nil && m != "" {
			if err := pause(t, desk, s, "Press any key to continue"); err != nil {
				logf("logout user=%s: %v", sess.User, describe(err))
				return 0
			}
		}
		m = ""
	}
	var first *menuItem
	if rule != nil && rule.item != "" {
		first = s.selects(strings.ToUpper(rule.item))
		if first != nil && !s.allows(first, sess) {
			first = nil
		}
	}
	if desk != nil {
		err = fullMenu(t, s, sess, lim, first, desk, m)
	} else {
		err = menu(t, s, sess, lim, first)
	}
	switch {
	case err == nil:
		t.Write(config.Expand(s.goodbye, sess.vars(false), nil))
	case errors.Is(err, errTimeLimit):
		t.Write("\r\n\r\nYour time is up." + config.Expand(s.goodbye, sess.vars(false), nil))
	case errors.Is(err, term.ErrTimeout):
		t.Write("\r\nIdle too long.\r\n")
	}
	logf("logout user=%s: %v", sess.User, describe(err))
	return 0
}

// describe: an error for the log, "done" for none
func describe(err error) string {
	if err == nil {
		return "done"
	}
	return err.Error()
}

// login: the user name and password until one is right, attempts tries
// or the login timeout
func login(t *term.Term, s *settings, sess *session) error {
	deadline := time.Now().Add(s.loginTimeout)
	// a terminal not known by the end is not a Commodore
	defer func() { t.WatchPETSCII = false }()
	if s.aol.enabled && s.aol.networks[netAOLnet] && s.aol.prompt != "" {
		// AOLnet's greeting, which an AOL client's script waits for
		if err := t.Write(s.aol.prompt + "\r\n"); err != nil {
			return err
		}
	}
	for try := 1; try <= s.attempts; try++ {
		if err := t.Write(s.loginPrompt); err != nil {
			return err
		}
		if s.autoppp.enabled {
			// a dialer that starts PPP at once: no name, a PPP frame
			ppp, err := sniffPPP(t, deadline)
			if err != nil {
				return err
			}
			if ppp {
				return errAutoPPP
			}
		}
		if s.aol.enabled {
			// an AOL client's Tymnet script, or its P3
			network, err := sniffAOL(t, s.aol, deadline)
			if err != nil {
				return err
			}
			if network != "" {
				return errAOL{network}
			}
		}
		name, err := t.ReadLine(deadline, s.maxInput, true, "")
		if errors.Is(err, term.ErrPETSCII) {
			// a Commodore's key: the prompt again, for it
			becomePETSCII(t, sess)
			try--
			continue
		}
		if err != nil {
			return err
		}
		if t.WatchPETSCII && name != "" {
			if name, err = settlePETSCII(t, s, sess, name, deadline); err != nil {
				return err
			}
		}
		name = strings.TrimSpace(name)
		if name == "" {
			try--
			continue
		}
		if s.aol.enabled {
			// an AOL client's AOLnet or SprintNet script
			if network := aolName(s.aol, name); network != "" {
				return errAOL{network}
			}
		}
		if s.guest.enabled && strings.EqualFold(name, s.guest.name) {
			// no password for a guest
			sess.User, sess.Auth = s.guest.name, "guest"
			logf("login user=%s auth=guest %v", sess.User, sess)
			return nil
		}
		if s.signup.enabled && strings.EqualFold(name, s.signup.name) {
			return signup(t, s, sess, deadline)
		}
		if err := t.Write(s.passwordPrompt); err != nil {
			return err
		}
		pw, err := t.ReadLine(deadline, s.maxInput*2, false, s.mask)
		if err != nil {
			return err
		}
		via := ""
		if s.userPattern.MatchString(name) {
			ctx, cancel := context.WithDeadline(context.Background(), deadline.Add(10*time.Second))
			via, err = auth.Authenticate(ctx, s.backends, name, pw, logf)
			cancel()
		} else {
			// not a name we take: the same answer, after the same time
			auth.Burn(pw)
			err = auth.ErrNoUser
		}
		if err == nil {
			sess.User, sess.Password, sess.Auth = name, pw, via
			logf("login user=%s auth=%s %v", name, via, sess)
			return nil
		}
		logf("failed login user=%s (%v) %v", auth.LogName(name, err), err, sess)
		time.Sleep(s.failDelay)
		if err := t.Write("\r\nLogin incorrect\r\n"); err != nil {
			return err
		}
		if terminated.Load() {
			return term.ErrHangup
		}
	}
	return errors.New("too many attempts")
}

// motd: the message of the day, motd then motd_file (read at each login,
// so that edits show at once), {placeholders} expanded
func motd(s *settings, sess *session) string {
	m := s.motd
	if s.motdFile != "" {
		b, err := os.ReadFile(s.motdFile)
		if err != nil {
			logf("motd_file: %v", err)
		} else {
			m += term.CRLF(string(b))
		}
	}
	return config.Expand(m, sess.vars(false), nil)
}

// menu until the caller hangs up, says goodbye, the time is up or a
// selection ends with after = hangup; first (if not nil) starts at once
func menu(t *term.Term, s *settings, sess *session, lim *limiter, first *menuItem) error {
	items := s.visible(sess)
	redraw := first == nil
	for {
		lim.mark(sess, time.Now())
		left, limited := lim.left(time.Now())
		if limited && left <= 0 {
			return errTimeLimit
		}
		idle := time.Now().Add(s.idleTimeout)
		if limited && lim.deadline.Before(idle) {
			idle = lim.deadline
		}
		if redraw && first == nil {
			var b strings.Builder
			b.WriteString(config.Expand(s.menuTitle, sess.vars(false), nil))
			width := len(s.hangup[0])
			for _, it := range items {
				width = max(width, len(it.key))
			}
			for _, it := range items {
				fmt.Fprintf(&b, "\r\n  [%s]%*s %s", it.key, width-len(it.key), "", it.label)
			}
			fmt.Fprintf(&b, "\r\n  [%s]%*s Goodbye (hang up)\r\n", s.hangup[0], width-len(s.hangup[0]), "")
			if err := t.Write(b.String()); err != nil {
				return err
			}
		}
		it := first
		first = nil
		if it == nil {
			if err := t.Write(config.Expand(s.menuPrompt, sess.vars(false), nil)); err != nil {
				return err
			}

			// a line (the key, the item's name or an alias: P, ppp), or
			// with hotkeys one key that selects at once
			var choice string
			var err error
			if s.hotkeys {
				if choice, err = t.ReadKey(idle); err == nil {
					t.Write(choice + "\r\n")
				}
			} else {
				choice, err = t.ReadLine(idle, s.maxInput, true, "")
			}
			choice = strings.ToUpper(strings.TrimSpace(choice))
			if err == io.EOF || contains(s.hangup, choice) {
				return nil
			}
			if errors.Is(err, term.ErrTimeout) && limited && !time.Now().Before(lim.deadline) {
				return errTimeLimit
			}
			if err != nil {
				return err
			}
			redraw = false
			if choice == "" {
				continue
			}
			if choice == "?" || choice == "MENU" {
				redraw = true
				continue
			}
			// what the caller may not use, it cannot tell from what is
			// not there
			if it = selectFrom(items, choice); it == nil {
				t.Write("Unknown selection; ? shows the menu.\r\n")
				continue
			}
		}
		// what the caller types from here on is the selection's: nothing
		// is read ahead

		sess.Selection = it.name
		lim.mark(sess, time.Now())
		logf("start %s user=%s mode=%s", it.name, sess.User, it.mode)
		err := launch(t, s, it, sess, lim.deadline, logf)
		if errors.Is(err, term.ErrHangup) || terminated.Load() {
			return term.ErrHangup
		}
		if errors.Is(err, errTimeLimit) {
			logf("%s: time limit", it.name)
			return errTimeLimit
		}
		redraw = true
		if err != nil {
			logf("%s: %v", it.name, err)
			t.Write("\r\n\r\n" + it.label + " is not available now.\r\n")
			continue
		}
		logf("end %s user=%s", it.name, sess.User)
		if it.after == "hangup" {
			return nil
		}
	}
}

// selects: the item a choice (upper case) selects
func (s *settings) selects(choice string) *menuItem {
	return selectFrom(s.items, choice)
}

// selectFrom: the item of items a choice (upper case) selects, or nil
func selectFrom(items []*menuItem, choice string) *menuItem {
	for _, it := range items {
		if contains(it.choices, choice) {
			return it
		}
	}
	return nil
}
