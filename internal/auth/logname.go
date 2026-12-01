// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"errors"
	"strconv"
)

// maxLogName is the maximum number of characters of a user name in a log
// line.
const maxLogName = 64

// UnknownUser is what a log line shows in place of a user name that no
// back end knows.
const UnknownUser = "(unknown)"

// LogName gives the user name of a failed login as a log line shows it.
// When err is ErrBadPassword, a back end knows the account: the name is
// shown in quotes, with control characters escaped and cut to maxLogName
// characters.  For all other errors, the name can be a password that the
// caller typed at the wrong prompt: the log line shows UnknownUser.
func LogName(user string, err error) string {
	if !errors.Is(err, ErrBadPassword) {
		return UnknownUser
	}
	if r := []rune(user); len(r) > maxLogName {
		user = string(r[:maxLogName]) + "..."
	}
	return strconv.Quote(user)
}
