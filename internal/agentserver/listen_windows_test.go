//go:build windows

package agentserver

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func readSecurityDescriptor(t *testing.T, path string) *windows.SECURITY_DESCRIPTOR {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd
}

func makeDirWithSDDL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(name, sa); err != nil {
		t.Fatal(err)
	}
}

func shortWindowsTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ag")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func checkWindowsSocketPermissions(t *testing.T, path string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd := readSecurityDescriptor(t, path)
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("socket DACL is not protected: %s (%v)", sd, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 2 {
		t.Fatalf("expected two socket ACEs: %s (%v)", sd, err)
	}
	var foundUser, foundSystem bool
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 {
			t.Fatalf("expected explicit socket grants: %s", sd)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		foundUser = foundUser || sid.Equals(user.User.Sid)
		foundSystem = foundSystem || sid.IsWellKnown(windows.WinLocalSystemSid)
	}
	if !foundUser || !foundSystem {
		t.Fatalf("expected current user and SYSTEM socket grants: %s", sd)
	}
}

func TestWindowsAgentDirectoryDACL(t *testing.T) {
	t.Parallel()
	const userSID = "S-1-5-21-1-2-3-1001"
	const owned = "O:" + userSID
	const grantUser = "(A;OICI;FA;;;" + userSID + ")"
	user, err := windows.StringToSid(userSID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		sddl string
		want bool
	}{
		{"inherited profile ACL", owned + "D:(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)" + grantUser, true},
		{"Users grant applies to directory", owned + "D:P" + grantUser + "(A;;FR;;;BU)", false},
		{"Users grant inherits onto socket", owned + "D:P" + grantUser + "(A;OIIO;FA;;;BU)", false},
		{"Users grant applies only to subdirectories", owned + "D:P" + grantUser + "(A;CIIO;FA;;;BU)", true},
		{"CREATOR OWNER grant inherits onto socket", owned + "D:P" + grantUser + "(A;OICIIO;FA;;;CO)", false},
		{"Users deny grants nothing", owned + "D:P(D;OI;FA;;;BU)" + grantUser, true},
		{"Users deny cannot offset a grant", owned + "D:P(D;OI;FA;;;BU)" + grantUser + "(A;OI;FA;;;BU)", false},
		{"only denies", owned + "D:P(D;OICI;FA;;;BU)", false},
		{"empty DACL", owned + "D:P", false},
		{"NULL DACL", owned + "D:NO_ACCESS_CONTROL", false},
		{"missing DACL", owned, false},
		{"no grant inherited onto socket", owned + "D:P(A;;FA;;;" + userSID + ")", false},
		{"administrator-owned parent", "O:BAD:P" + grantUser, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(tc.sddl)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateWindowsAgentDirectory(sd, user); (err == nil) != tc.want {
				t.Fatalf("validateWindowsAgentDirectory(%s) = %v, want accepted=%t", tc.sddl, err, tc.want)
			}
		})
	}
}

func TestWindowsAgentSocketFiles(t *testing.T) {
	t.Run("reject Users grant", func(t *testing.T) {
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(shortWindowsTempDir(t), "o")
		makeDirWithSDDL(t, dir, fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)(A;OICI;FA;;;BU)", user.User.Sid))
		path := filepath.Join(dir, "a.sock")
		app := newMockApp(false)
		defer app.stop()
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = srv.Close() }()
		if err := srv.Start("unix:" + path); err == nil {
			t.Fatal("listener accepted a socket directory granting access to Users")
		} else if !strings.Contains(err.Error(), "parent directory") {
			t.Fatal(err)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("socket should be absent: %v", err)
		}
	})
	t.Run("replace stale socket", func(t *testing.T) {
		path := filepath.Join(shortWindowsTempDir(t), "a.sock")
		stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		stale.SetUnlinkOnClose(false)
		if err := stale.Close(); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSocket == 0 {
			t.Fatalf("expected stale socket: %v (%v)", info, err)
		}
		listener, err := listenAgentSocket(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		checkWindowsSocketPermissions(t, path)
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
	})
	t.Run("reject long UTF-8 path", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), strings.Repeat("界", 36))
		listener, err := listenAgentSocket(path)
		if err == nil {
			_ = listener.Close()
			t.Fatal("listening succeeded with a path longer than 107 bytes")
		}
		if !strings.Contains(err.Error(), "maximum is 107 UTF-8 bytes") {
			t.Fatal(err)
		}
	})
}
