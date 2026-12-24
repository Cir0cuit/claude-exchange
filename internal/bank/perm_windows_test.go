//go:build windows

package bank

import "testing"

// assertSharePerms is a no-op on Windows, where SharePerm does nothing.
func assertSharePerms(t *testing.T, root string) {}
