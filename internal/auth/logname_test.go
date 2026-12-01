// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package auth

import (
	"fmt"
	"strings"
	"testing"
)

// TestLogName: only a known account's name goes in the log, quoted and cut
func TestLogName(t *testing.T) {
	if got := LogName("hunter2", ErrNoUser); got != UnknownUser {
		t.Errorf("unknown user: %s", got)
	}
	if got := LogName("hunter2", fmt.Errorf("backend down")); got != UnknownUser {
		t.Errorf("other error: %s", got)
	}
	if got := LogName("alice", ErrBadPassword); got != `"alice"` {
		t.Errorf("known user: %s", got)
	}
	if got := LogName("al\x1bice", fmt.Errorf("x: %w", ErrBadPassword)); got != `"al\x1bice"` {
		t.Errorf("control character: %s", got)
	}
	if got := LogName(strings.Repeat("a", 100), ErrBadPassword); len(got) != maxLogName+5 {
		t.Errorf("long name: %d %s", len(got), got)
	}
}
