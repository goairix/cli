package stack

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPrivateDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	if err := privateDir(path); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(path); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(path, "manager")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(child); err != nil {
		t.Fatalf("inherited DACL: %v", err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(path); err == nil {
		t.Fatal("accepted Everyone access")
	}
}

func TestWindowsDesktopMountSource(t *testing.T) {
	for _, source := range []string{"/run/desktop/mnt/host/c/demo folder/config", "/host_mnt/c/demo folder/config", "C:/demo folder/config"} {
		if got := desktopMountSource(source); got != `C:\demo folder\config` {
			t.Errorf("%q: %q", source, got)
		}
	}
}
