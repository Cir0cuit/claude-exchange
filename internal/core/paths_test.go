package core

import "testing"

func TestDriveFromUnix(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"/c/Users/x/file.txt", `C:\Users\x\file.txt`},
		{"/d", `D:\`},
		{"/d/", `D:\`},
		{"/mnt/e/data", `E:\data`},
		{"/home/x", "/home/x"},
		{"/cc/x", "/cc/x"},
		{`C:\Users\x`, `C:\Users\x`},
		{"relative/c", "relative/c"},
		{"", ""},
	} {
		if got := driveFromUnix(tc.in); got != tc.want {
			t.Errorf("driveFromUnix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
