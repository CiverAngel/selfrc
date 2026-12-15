//go:build windows

package main

import (
	"golang.org/x/sys/windows"
)

// lockDir limits dir (and everything later created inside it) to the
// current account, Administrators and SYSTEM. The folder holds the
// Tailscale key and the passcode hashes, which must not be readable by
// other people who log in to this computer.
//
// Only the access list is replaced, never the owner. Tailscale's own
// hardening also sets the owner, which needs a right that ordinary
// folders on a second drive do not give ("Access is denied" on D:\), so
// the Tailscale folder is deliberately not named "tailscale" (that name
// is what turns Tailscale's version on).
//
// usersRead also lets every local user read (the service's public folder,
// where the window finds the engine).
func lockDir(dir string, usersRead bool) error {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return err
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	full := func(sid *windows.SID, kind windows.TRUSTEE_TYPE) windows.EXPLICIT_ACCESS {
		return windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.SET_ACCESS,
			Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  kind,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		}
	}
	entries := []windows.EXPLICIT_ACCESS{
		full(user.User.Sid, windows.TRUSTEE_IS_USER),
		full(admins, windows.TRUSTEE_IS_WELL_KNOWN_GROUP),
		full(system, windows.TRUSTEE_IS_WELL_KNOWN_GROUP),
	}
	if usersRead {
		users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
		if err != nil {
			return err
		}
		r := full(users, windows.TRUSTEE_IS_WELL_KNOWN_GROUP)
		r.AccessPermissions = windows.GENERIC_READ | windows.GENERIC_EXECUTE
		entries = append(entries, r)
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil)
}

// hostLock makes sure only one engine shares this computer. release gives
// the lock up; Windows also drops it when the process ends, however it
// ends. One made by the service's engine (SYSTEM) cannot even be opened by
// a normal account: that counts as taken too.
func hostLock() (release func(), ok bool) {
	name, _ := windows.UTF16PtrFromString(`Global\SelfRC-host`)
	h, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS || err == windows.ERROR_ACCESS_DENIED {
		if h != 0 {
			windows.CloseHandle(h)
		}
		return nil, false
	}
	if err != nil {
		return func() {}, true // cannot tell; go ahead
	}
	return func() { windows.CloseHandle(h) }, true
}

// openURL opens a web page in the default browser.
func openURL(u string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	file, err := windows.UTF16PtrFromString(u)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}
