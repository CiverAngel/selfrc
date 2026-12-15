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
func lockDir(dir string) error {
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
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
		full(user.User.Sid, windows.TRUSTEE_IS_USER),
		full(admins, windows.TRUSTEE_IS_WELL_KNOWN_GROUP),
		full(system, windows.TRUSTEE_IS_WELL_KNOWN_GROUP),
	}, nil)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil)
}

// singleInstance reports whether this is the only SelfRC sharing this
// computer. The mutex lives as long as the process; Windows drops it when
// the process ends, however it ends.
func singleInstance() bool {
	name, _ := windows.UTF16PtrFromString(`Global\SelfRC-host`)
	_, err := windows.CreateMutex(nil, false, name)
	return err != windows.ERROR_ALREADY_EXISTS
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
