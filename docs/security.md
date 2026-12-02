# Security notes


- Asterisk usually runs as its own user. That user must be able to read
  the users file and dmodem-login.conf, and no other user must be able to
  read them. dmodem-login.conf can contain database and LDAP passwords.
- If dmodem-login runs as root, the Asterisk of app_dmodem also runs as root.
  Root is necessary for `auth = system` with local accounts, or for
  `run_as`.
- `run_as` never runs a program as root, or as an account with a uid
  below `[system] min_uid`. `run_as = {user}` works only for logins with
  `auth = system`. A name in the users file, SQL or LDAP can be the same
  as the name of a system account. That does not make the caller the
  owner of the system account.
- A `run_as` program gets only some variables of the environment of
  dmodem-login: `PATH`, `TERM`, `LANG`, `LANGUAGE`, `LC_*` and `TZ`. It
  also gets `HOME`, `USER`, `LOGNAME`, `SHELL` and the `MODEM_*`
  variables of the session. Use the item key `keep_env` to give it more
  variables. `keep_env = *` gives it all of them.
- Drop files go in a new 0700 directory for each run. dmodem-login does
  not follow symbolic links when it writes them. Make sure that only root
  can write to `dropfile_dir`.
- dmodem-login gives the password to the selection, unless
  `pass_password = no`. In the environment, the same user and root can
  read the password (`/proc/PID/environ`). If the program reads the
  session file, use `session_file` to keep the password out of the
  environment.
- Do not put `{password}` in a command line. Other users can see the
  arguments of all processes. Use `MODEM_PASSWORD` or the session file.
- On many networks, it is possible to forge the caller ID. With
  `[number] user`, any caller who presents the number logs in. Use this
  feature only for numbers that your own network can confirm.
- With the signup setting `pending = yes` (the default), new accounts
  stay locked until you unlock them. With `pending = no`, each caller gets
  an account and access to all items that have no `users` or `groups`.
  Give `guest = yes` to public items, and give the other items to groups
  only.
- A signup can make accounts in SQL, LDAP and the system (refer to
  [New accounts in each backend](authentication.md#new-accounts-in-each-backend)).
  The account of `[ldap] add_bind_dn` can add entries: give it access to
  the `add_dn` branch only. `[system] create_command` runs as the user of
  dmodem-login, which is root for `useradd`. Use `pending = yes` with these
  backends, and keep the password of `add_bind_dn` out of a configuration
  file that other users can read.
- The socket of a server is only as safe as its permissions. Each user
  who can connect to it gets a login prompt. With `trust_user`, that user
  can log in as any user that they name. Use `socket_mode` and
  `socket_group` to limit the socket to Asterisk or the front menu.
  dmodem-login refuses `trust_user` on a `tcp:` listener, and with a
  `socket_mode` that lets other users connect.
- The auth socket tells if a password is correct. Thus each user who can
  connect to it can use it to guess passwords. dmodem-login sends each
  "wrong password" answer `fail_delay` late. Limit the socket to the user
  of the BBS (`socket_mode` 0660 or 0600, `socket_group`, `allow_users`).
  dmodem-login refuses a mode that gives access to other users, and it also
  refuses TCP.
- The LDAP provider (`[ldapd]`) also tells if a password is correct, and
  it can listen on a network. Each failed bind waits for `fail_delay`.
  With `require_tls = yes` (the default), a password from a network must
  go through TLS. Do not open the LDAP ports to the internet if it is not
  necessary. `bind_password` must be a hash. Refer to
  [the LDAP provider](ldap-provider.md).
- The PAP of AutoPPP sends the password as clear text on the line, as all
  PAP does. On a SIP trunk, use SRTP or a network that you trust.
- The pppd plugin lets a logged-in peer use only the remote address of
  the pppd command line (`local:remote`, from `[ppp_pool]`).
- The log (by default, the auth facility of syslog) records logins,
  failures and selections. It never records passwords. dmodem-login never
  writes the log to the line, because the caller can see the line.
- After a failed login, the log shows the user name only if a backend
  knows the account (the password was wrong). For other names, the log
  shows `(unknown)`, because a caller can type a password at the name
  prompt by mistake. The log shows a name in quotes, with control
  characters escaped, and cuts a long name at 64 characters. The LDAP
  provider does the same for the DN of a failed bind.
- The daily time limit (`daily_limit`) counts the use of a user name in
  lower case. Thus `ALICE` and `alice` use one limit, because most
  backends match names in all cases.
- The sample systemd units limit each service. The LDAP provider reads
  requests from the network. Its unit runs it as the system account
  `dmodem-login`, with only `CAP_NET_BIND_SERVICE`. The auth socket runs
  as root without other capabilities, with a read-only `/usr` and `/etc`.
  The `-serve` unit keeps what the menu programs and pppd need. Refer to
  [Under systemd](running.md#under-systemd).
