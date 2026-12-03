# Call statistics

dmodem-login keeps call statistics for each user. For each protocol, the
statistics show:

- The number of calls that used the protocol.
- The total connected time.
- The total bytes from the caller and to the caller.

The statistics also keep all the calls of each user. The caller sees the
last 5. For each call, they show:

- The connect rate (`tx/rx` bit/s).
- The modulation (for example, V.34) and the error correction and
  compression (for example, LAPM/V.42bis).
- The protocols that the call used.
- The bytes from the caller and to the caller.
- The date and time of the start and of the end of the call.

The connect rate and the modulation come from `app_dmodem`
(`DMODEM_RATE`, `DMODEM_MODULATION`). If they are not known, they are
empty.

## Where the statistics are

Each user has a file: `state_dir/stats/USER.json`. `USER` is the user
name in lower case, as for the daily use (`state_dir/usage/USER`). The
file is a JSON object:

```json
{
  "user": "alice",
  "protocols": {
    "login": {"calls": 2, "seconds": 95, "bytes_from_caller": 312,
              "bytes_to_caller": 6120, "seconds_not_counted": 0},
    "ppp":   {"calls": 1, "seconds": 1800, "bytes_from_caller": 0,
              "bytes_to_caller": 0, "seconds_not_counted": 1800}
  },
  "calls": [
    {"start": "2026-12-03T20:00:00Z", "end": "2026-12-03T20:31:35Z",
     "rate": "33600/31200", "modulation": "V.34", "link": "LAPM/V.42bis",
     "protocols": ["login", "ppp"], "bytes_from_caller": 156,
     "bytes_to_caller": 3060, "bytes_counted": false}
  ]
}
```

The newest call is the last in `calls`. This file keeps only the last 5
calls, for the `mode = stats` item.

dmodem-login also keeps all the calls of each user in
`state_dir/stats/USER.calls`. Each line of this file is one call, as a
JSON object with the same fields as an item of `calls`. The oldest call
is the first line. dmodem-login does not delete or trim this file. To
keep it small, you can move or compress old files yourself.

The files have the mode 0600. dmodem-login locks `USER.json` when it adds
a call to the two files. Thus calls that occur at the same time do not
lose data.

dmodem-login does not keep statistics for the guest account, or for a
call without a login. A login by AOL is not a dmodem-login login: the AOL
host keeps its own statistics.

If `state_dir` is not set, dmodem-login uses the first directory of
`$STATE_DIRECTORY`. systemd sets this variable from `StateDirectory=`.
If the variable is not set, dmodem-login uses `/var/lib/dmodem-login`.

## Protocols

A protocol is the part of the call that carried the bytes of the caller:

| Protocol | The part of the call |
|----------|----------------------|
| `login` | The login, the menu and the built-in items of dmodem-login. |
| `ppp` | AutoPPP (pppd that starts at the login prompt). |
| `telnet`, `rlogin`, `tcp` | An item with this `mode`. `mode = unix` is `tcp`. |
| `handoff` | An item with `handoff = yes`. |
| `exec` | An item with `mode = exec` (a program on the line). |

To use a different name, set `protocol =` in the item. For example, the
sample sets `protocol = ppp` in `[item ppp]`.

## Which bytes are counted

dmodem-login counts the bytes that go through it:

- The login, the menu and the built-in items.
- The bytes of `telnet`, `rlogin` and `tcp` items. dmodem-login copies
  these bytes between the line and the server.
- The bytes of `handoff` items. The server has the line, thus the server
  must tell the bytes. Before the server closes the connection, it sends
  these lines:

  ```
  BYTES_FROM_CALLER=1234
  BYTES_TO_CALLER=56789
  ```

  The BBS sends these lines. If a server does not send them, the bytes of
  the part are not counted.

The bytes of a program on the line (`mode = exec`, and AutoPPP) do not
go through dmodem-login. dmodem-login cannot count them, but for one
case: with `dmodem-login -serve` on a pty (a server without
`handoff = yes` from `app_dmodem`), the server copies all the bytes of
the call. Then the server counts all the bytes, and each part of the call
is counted.

When the bytes of a part are not counted:

- `seconds_not_counted` of the protocol gets the time of the part.
- `bytes_counted` of the call is `false`.

## Show the statistics to the caller

An item with `mode = stats` shows the statistics of the caller on the
line. The sample has this item:

```ini
[item stats]
key = ST
label = Your calls
mode = stats
```

A `*` shows a protocol or a call with bytes that are not counted.
