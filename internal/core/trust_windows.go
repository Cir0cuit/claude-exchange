//go:build windows

package core

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	advapi32                 = syscall.NewLazyDLL("advapi32.dll")
	procGetNamedSecurityInfo = advapi32.NewProc("GetNamedSecurityInfoW")
	procSecurityToText       = advapi32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
)

// OnlyMine returns nil when nobody but this user and the administrators can
// change what is at path: it belongs to one of them, no other account has the
// right to write to it, and none can replace a folder above it.
func OnlyMine(path string) error {
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if p, err = filepath.Abs(p); err != nil {
		return err
	}
	me, err := userSID()
	if err != nil {
		return fmt.Errorf("the account of this user cannot be told: %w", err)
	}
	for above := false; ; above = true {
		sddl, err := securityText(p)
		if err != nil {
			return fmt.Errorf("the permissions of %s cannot be read: %w", p, err)
		}
		if err := sddlOnlyMine(sddl, me, above); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if filepath.Dir(p) == p {
			return nil
		}
		p = filepath.Dir(p)
	}
}

func userSID() (string, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String()
}

// securityText is the owner and the access list of path in the text form of
// Windows (SDDL).
func securityText(path string) (string, error) {
	const (
		fileObject = 1
		ownerDACL  = 0x1 | 0x4
		revision   = 1
	)
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	var sd uintptr
	if code, _, _ := procGetNamedSecurityInfo.Call(uintptr(unsafe.Pointer(name)), fileObject, ownerDACL, 0, 0, 0, 0, uintptr(unsafe.Pointer(&sd))); code != 0 {
		return "", syscall.Errno(code)
	}
	defer syscall.LocalFree(syscall.Handle(sd))
	var text *uint16
	var size uint32
	if ok, _, err := procSecurityToText.Call(sd, revision, ownerDACL, uintptr(unsafe.Pointer(&text)), uintptr(unsafe.Pointer(&size))); ok == 0 {
		return "", err
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(text)))
	return syscall.UTF16ToString(unsafe.Slice(text, size)), nil
}
