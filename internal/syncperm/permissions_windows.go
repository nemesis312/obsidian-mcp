package syncperm

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

const ownerAndDACL = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION

// Private accepts only ACLs whose grants name the current user or Windows
// administrative principals. Inspect inheritable grants too: this directory
// may supply permissions to future journal and object files.
func Private(file *os.File) bool {
	sd, err := security(file)
	if err != nil {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	trusted := func(sid *windows.SID) bool {
		return sid.Equals(user.User.Sid) || sid.IsWellKnown(windows.WinLocalSystemSid) ||
			sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !trusted(owner) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return false
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if !trusted(sid) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Same requires the replacement to preserve owner and discretionary ACL.
func Same(original, replacement *os.File) bool {
	a, err := security(original)
	if err != nil {
		return false
	}
	b, err := security(replacement)
	if err != nil {
		return false
	}
	old, next := a.String(), b.String()
	return old != "" && old == next
}

func security(file *os.File) (*windows.SECURITY_DESCRIPTOR, error) {
	return windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, ownerAndDACL)
}
