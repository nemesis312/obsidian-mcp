package vault

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSharedStageRejectsBroadACLBeforeWrite(t *testing.T) {
	path := t.TempDir()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;FR;;;BU)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := writeSharedStage(dir, "next", []byte("fixture"), 0o644, ""); !errors.Is(err, errSharedStagePermissions) {
		t.Fatalf("expected permission refusal, got %v", err)
	}
	data, err := dir.ReadFile("next")
	if err != nil || len(data) != 0 {
		t.Fatalf("staging file must remain empty: %d bytes, %v", len(data), err)
	}
}
