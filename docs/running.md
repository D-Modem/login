# Running it from app_dmodem


`app_dmodem` is the Asterisk module of
[D-Modem](https://github.com/D-Modem/D-Modem) (`frontend/asterisk/`).
It gives the line of the caller to dmodem-login in one of two ways:

- It starts dmodem-login for each call (`mode = exec`).
- It connects each call to one `dmodem-login -serve` on a unix socket
  (`mode = unix`, refer to the section below).

## A program for each call

app_dmodem runs dmodem-login as a `mode = exec` program on the line of the
caller:

```
; dmodem.conf
[menu]
mode = exec
command = exec /usr/local/bin/dmodem-login -config /etc/asterisk/dmodem-login.conf

; extensions.conf
exten => 5551000,1,DModem(menu)
 same => n,Hangup()
```

dmodem-login reads the details of the call from the environment of
app_dmodem. The details are `DMODEM_RATE` (tx/rx bit/s),
`DMODEM_CALLERID`, `DMODEM_DIALED`, `DMODEM_CHANNEL`, `DMODEM_PROFILE`
and `DMODEM_PEER` (the SIP address of the call). For `DMODEM_DIALED`,
the app_dmodem must be a version that sets it. The `-rate`, `-callerid`
and `-dialed` options can set these values in place of the environment.
For example, use them under a getty on a different modem.

The line is raw (the pty of app_dmodem). dmodem-login itself echoes and
edits the text that the caller types. When dmodem-login exits, the call
hangs up. The same occurs when the selection exits.

## One server on a unix socket

`dmodem-login -serve` listens on `[server] listen` (a unix socket, or
`tcp:host:port`). app_dmodem connects each call to it:

```
; dmodem.conf
[menu]
mode = unix
path = /run/dmodem-login/dmodem-login.sock
header = yes

; dmodem-login.conf
[server]
listen = /run/dmodem-login/dmodem-login.sock
socket_mode = 0660
socket_group = asterisk
```

A socket has no environment. Thus `header = yes` in app_dmodem sends
the details of the call first. The header has these items, in this
sequence:

1. `DMODEM_CHANNEL`, `DMODEM_PROFILE`, `DMODEM_RATE`,
   `DMODEM_CALLERID`, `DMODEM_DIALED`, `DMODEM_CONNECTED` (Unix time)
   and `DMODEM_PEER`, one `NAME=value` on each line.
2. An empty line.
3. The bytes from the caller.

`[server] header = yes` (the default) reads the header. With
`header = no`, the bytes of the caller come from the start, and the
details are unknown.

Each connection gets its own session. The session is a new pty with
dmodem-login on it, the same as with `mode = exec`. Thus pppd, shells and
`^C` operate in the same way. When the caller hangs up, the pty hangs
up. When the session ends, it closes the connection, and the call hangs
up.

If many callers call at the same time, there are many connections.
app_dmodem connects each call separately. The server serves each
connection in its own session, to a maximum of `max_sessions`. Some
items send the caller to a server (`mode = unix`, `tcp`, `telnet`,
`rlogin`), for example, to a BBS. Such an item opens a new connection
for that caller from the session of the caller. Then it copies the bytes
between that connection and the line of the session.

### The handoff: the line itself, nothing copied

With `handoff = yes` in app_dmodem, the line of the modem is a pty.
The terminal of the pty comes with the header (`SCM_RIGHTS`). Then the
session runs on that terminal, as on a serial port. The menu, a shell
and pppd (which must have a tty) are on the line of the modem itself.
`-serve` copies nothing.

After the header, the connection carries no more data. It stays open
while the session continues. When the caller hangs up, the connection
closes and the session hangs up (`SIGHUP`). When the session ends, it
closes the connection. Then app_dmodem hangs up after the last bytes
go out.

An item with `handoff = yes` (`mode = unix`, `header = yes`) does the
same to its server:

1. The line of the session goes to the server with the header.
2. The menu waits.
3. Before the server closes the connection, it can send the bytes of
   the session (`BYTES_FROM_CALLER=n` and `BYTES_TO_CALLER=n` lines). The
   menu adds them to the call statistics (refer to
   [statistics.md](statistics.md)).
4. When the server closes the connection, the line comes back to the
   menu. `after = menu` shows the menu again.

The `[listen]` of the BBS with `handoff = yes` accepts the line. Bytes
that the menu read but did not use, and the `send` of the item, come on
the connection immediately after the header. The time limit continues to
apply. At the deadline, the menu closes the connection and gets the line
back.

```
; dmodem.conf
[menu]
mode = unix
path = /run/dmodem-login/dmodem-login.sock
header = yes
handoff = yes

; dmodem-login.conf
[item bbs]
key = B
mode = unix
path = /run/bbs/handoff.sock
header = yes
handoff = yes
after = menu
```

Without `handoff`, or on TCP, dmodem-login copies the bytes, as described above.

| `[server]` option | default | |
|---|---|---|
| `listen` | `/run/dmodem-login/dmodem-login.sock` | the path of a unix socket, or `tcp:host:port` |
| `socket_mode` | `0660` | the permissions of the socket: the users that can connect |
| `socket_group` | | the group of the socket, for example, the group of Asterisk |
| `header` | `yes` | read the session header first |
| `header_timeout` | `10` | the maximum time in seconds until the header comes |
| `trust_user` | `no` | the `MODEM_USER` of a header is already logged in (refer to the section below) |
| `max_sessions` | `32` | the maximum number of sessions at the same time. More callers hear that the lines are busy |

`-listen PATH` overrides `listen`. `SIGTERM` hangs up all sessions,
removes the socket and stops the server. If a server stopped
unexpectedly and left an old socket, the new server replaces that socket
when it starts. It does not replace a socket that is in use.
[dmodem-login.service.sample](../samples/dmodem-login.service.sample) runs the
server under systemd. systemd also makes `/run/dmodem-login`. dmodem-login
records each connection in the log, with the pid and uid of its peer.

## Under systemd

`make install` installs three units in `/etc/systemd/system`. It makes
each unit from its sample in `samples/`, with the paths of `BINDIR` and
`CONF_DIR`:

| Unit | What it runs |
| --- | --- |
| `dmodem-login.service` | `dmodem-login -serve`, the server on the unix socket (the section above) |
| `dmodem-login-authd.service` | the auth socket alone, for the BBS (refer to [Authentication](authentication.md)) |
| `dmodem-login-ldapd.service` | the LDAP provider alone (refer to [The LDAP provider](ldap-provider.md)) |

Each sample unit limits its service with the systemd sandbox settings.
The settings agree with what each service needs:

- `dmodem-login-ldapd.service` runs as the system account
  `dmodem-login`, not as root. It has only `CAP_NET_BIND_SERVICE`, for the
  ports 389 and 636. The file system is read-only, except the users file
  (for password changes). Make the account, and let it read the
  configuration, before you start the unit. The comments at the start
  of the unit give the commands. For `auth = system` (pam_unix), the
  provider must run as root. The comments of the unit tell what to
  change.
- `dmodem-login-authd.service` runs as root, but has only the
  capabilities to read the files of other accounts, to set the group of
  the socket, and to write audit records. `/usr` and `/etc` are
  read-only.
- `dmodem-login.service` (and the unit of FreePBX) runs menu programs as
  root and as the accounts of callers (`run_as`), and pppd. Thus it keeps
  setuid programs, `/dev/ppp`, writes to `/etc` and the home directories.
  It has a private `/tmp`, a read-only `/usr`, and no capabilities that
  these programs do not use.

`make install` does not replace a unit that is already there. Thus, your
changes to a unit stay. `make install` does not enable or start a unit.
Enable only the unit that you use. `dmodem-login -serve` also answers the
auth socket and the LDAP provider. Thus, do not enable the other two
units with `dmodem-login.service`.

Do these steps as root, after `make install`:

```
systemctl daemon-reload
systemctl enable --now dmodem-login     # or dmodem-login-authd, or dmodem-login-ldapd
```

`SYSTEMD_UNIT_DIR` selects a different directory for the units, for
example `make install SYSTEMD_UNIT_DIR=/usr/local/lib/systemd/system`.
`make install-freepbx` and `make install-dialup` also use it.

`make install-freepbx` installs its own `dmodem-login.service`, with
`/etc/dmodem-login`. It also keeps a unit that is already there. Thus, if
you ran `make install` before, remove
`/etc/systemd/system/dmodem-login.service` before `make install-freepbx`.

## On FreePBX

[freepbx/](../freepbx/README.md) is a configuration that is ready to use
for FreePBX 16 and 17 with the FreePBX module of D-Modem. It has these
parts:

- Logins from a users file.
- One `dmodem-login -serve` under systemd.
- The D-Modem profile and the inbound route that send calls to the
  server.

`make install-freepbx` installs it.

## Command-line options

| Option | What it does |
| --- | --- |
| `-config FILE` | The configuration file. The default is `/etc/asterisk/dmodem-login.conf`. |
| `-check` | Checks the configuration, then stops. |
| `-setup` | Opens the setup screens on this terminal (refer to [The sysop's setup](setup.md)). |
| `-serve` | Serves the sessions on the `[server]` socket (refer to [One server on a unix socket](#one-server-on-a-unix-socket)). |
| `-listen PATH` | With `-serve`: listens on this unix socket (or `tcp:host:port`) in place of `[server] listen`. |
| `-authd` | Answers only the auth socket of `[authd]` (refer to [Authentication](authentication.md)). `-serve` also answers it. |
| `-ldapd` | Answers only the LDAP provider of `[ldapd]` (refer to [The LDAP provider](ldap-provider.md)). `-serve` also answers it. |
| `-hash` | Reads a password, writes its bcrypt hash for the users file, then stops. |
| `-init-db` | Makes the users table in the `[sql]` database if it is not there, then stops. If `[sql]` has no `query`, it makes sure that the table of the BBS is there (refer to [Authentication](authentication.md#use-the-users-of-the-bbs)). |
| `-init-user USER` | With `-init-db`: adds this user if the table does not have the user. dmodem-login reads the password. |
| `-sysop` | With `-init-user`: also puts the user in `[groups] sysops` in the configuration file. In the table of the BBS, the user also becomes a sysop. |
| `-rate RATE` | The connect rate, tx/rx bit/s. The default is `$DMODEM_RATE`. |
| `-dialed NUMBER` | The dialed number. The default is `$DMODEM_DIALED`. |
| `-callerid NUMBER` | The number of the caller. The default is `$DMODEM_CALLERID`. |

`-upstream` is for internal use only: `-serve` starts each session with it.
