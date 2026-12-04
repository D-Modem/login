// Copyright (C) 2026 D-Modem Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"os"
	"testing"
)

// TestMain runs the tests with the default state_dir in a temporary
// directory, so that the sessions of the tests (and the programs that
// they start) keep their call statistics there and not in
// /var/lib/dmodem-login.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "dmodem-login-state-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("STATE_DIRECTORY", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
