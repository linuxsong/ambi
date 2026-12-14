//go:build windows

package ui

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Tag Winsock and Win32 errors so that a crashing test process cannot be
// mistaken for a failed connection.
const agentProbeDialError = 1 << 28

func TestWindowsAgentUnixSocketProbe(t *testing.T) {
	if path := os.Getenv("AMBI_AGENT_PROBE_PATH"); path != "" {
		os.Exit(agentProbeConnect(path, os.Getenv("AMBI_AGENT_PROBE_SID")))
	}
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 on the Windows VM to run the AF_UNIX ACL probe")
	}
	if windows.NewLazySystemDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil {
		t.Skip("the AF_UNIX ACL probe requires Windows account and filesystem semantics; running under Wine")
	}
	user, password := os.Getenv("AMBI_AGENT_PROBE_USER"), os.Getenv("AMBI_AGENT_PROBE_PASSWORD")
	if user == "" || password == "" {
		t.Skip("AMBI_AGENT_PROBE_USER and AMBI_AGENT_PROBE_PASSWORD are unset; use vm-test.sh with an image provisioned by vm-setup.cmd")
	}

	version := windows.RtlGetVersion()
	t.Logf("Windows %d.%d.%d, PROCESSOR_ARCHITECTURE=%s, PROCESSOR_ARCHITEW6432=%s",
		version.MajorVersion, version.MinorVersion, version.BuildNumber,
		os.Getenv("PROCESSOR_ARCHITECTURE"), os.Getenv("PROCESSOR_ARCHITEW6432"))
	for _, name := range []string{"TEMP", "LOCALAPPDATA"} {
		t.Run(name, func(t *testing.T) {
			path := os.Getenv(name)
			t.Logf("%s=%q SDDL=%s", name, path, agentProbeSecurity(t, path))
		})
	}

	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	clientSID, _, _, err := windows.LookupSID("", user)
	if err != nil {
		t.Fatal(err)
	}
	if clientSID.Equals(owner.User.Sid) {
		t.Fatal("probe account must differ from the listener account")
	}
	t.Logf("listener SID=%s; probe account %s SID=%s", owner.User.Sid, user, clientSID)

	public, err := windows.KnownFolderPath(windows.FOLDERID_PublicDocuments, 0)
	if err != nil {
		t.Fatal(err)
	}
	privateDirectory := fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)", owner.User.Sid)
	privateSocket := fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;SY)", owner.User.Sid)
	// Give Users traverse access on the common root, with no inheritable ACE
	// for Users. Each case supplies its own directory and socket permissions.
	root := filepath.Join(public, "ambi-afunix-"+rand.Text())
	agentProbeMakeDirectory(t, root, privateDirectory+"(A;;0x20;;;BU)")
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})

	t.Run("stale", func(t *testing.T) {
		path := filepath.Join(root, "stale.sock")
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		listener.SetUnlinkOnClose(false)
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("os.Lstat of stale socket: mode=%v ModeSocket=%t", info.Mode(), info.Mode()&os.ModeSocket != 0)
	})

	t.Run("path-length", func(t *testing.T) {
		for _, size := range []int{107, 108, 109} {
			for _, character := range []string{"x", "界"} {
				available := size - len(root) - 1
				if available < len(character) {
					t.Fatalf("probe directory %q is too long to construct a %d-byte path", root, size)
				}
				name := strings.Repeat(character, available/len(character)) + strings.Repeat("x", available%len(character))
				path := filepath.Join(root, name)
				listener, err := net.Listen("unix", path)
				t.Logf("net.Listen: character=%q bytes=%d UTF-16 units=%d error=%v",
					character, len(path), len(utf16.Encode([]rune(path))), err)
				if err == nil {
					listener.Close()
				}
			}
		}
	})

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	work, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		open      bool
		protected bool
	}{
		{"open-inherited", true, false}, // Positive control, including launch from the job directory.
		{"open-protected", true, true},
		{"private-inherited", false, false},
		{"private-protected", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(root, tc.name)
			dacl := privateDirectory
			if tc.open {
				dacl += "(A;OICI;FA;;;BU)"
			}
			agentProbeMakeDirectory(t, dir, dacl)
			t.Logf("directory SDDL=%s", agentProbeSecurity(t, dir))

			path := filepath.Join(dir, "a.sock")
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			t.Logf("socket after bind SDDL=%s", agentProbeSecurity(t, path))
			if tc.protected {
				agentProbeSetDACL(t, path, privateSocket)
				sd := agentProbeSecurity(t, path)
				t.Logf("socket after setting protected DACL SDDL=%s", sd)
				control, _, err := sd.Control()
				if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
					t.Fatalf("socket DACL protection: control=%#x error=%v", control, err)
				}
			}

			conn, err := net.DialTimeout("unix", path, 5*time.Second)
			if err != nil {
				t.Fatalf("listener account could not connect: %v", err)
			}
			conn.Close()
			t.Log("listener account connected")

			code, err := runAgentProbeClient(exe, work, user, password, clientSID.String(), path)
			positiveControl := tc.open && !tc.protected
			if positiveControl && (errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_DIRECTORY)) {
				t.Logf("could not launch the test binary from the VM job directory: %v; retrying from Public Documents", err)
				copyDir := filepath.Join(root, "client")
				agentProbeMakeDirectory(t, copyDir, privateDirectory+"(A;OICI;GRGX;;;BU)")
				data, err := os.ReadFile(exe)
				if err != nil {
					t.Fatal(err)
				}
				copyExe := filepath.Join(copyDir, "probe.exe")
				if err := os.WriteFile(copyExe, data, 0o700); err != nil {
					t.Fatal(err)
				}
				exe, work = copyExe, copyDir
				code, err = runAgentProbeClient(exe, work, user, password, clientSID.String(), path)
			}
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case code == 0:
				t.Logf("probe account connected (executable=%q)", exe)
			case code>>16 == agentProbeDialError>>16:
				errno := syscall.Errno(code & 0xffff)
				t.Logf("probe account dial failed: Windows error %d (%v)", uint32(errno), errno)
				if positiveControl {
					t.Fatal("the probe account must connect in the open-directory, inherited-DACL control")
				}
			default:
				t.Fatalf("unexpected probe process exit code %#x (2: wrong or administrative token; 3: dial error without a Windows error code)", code)
			}
		})
	}
	t.Run("agent-listener", func(t *testing.T) {
		dir := filepath.Join(root, "agent")
		agentProbeMakeDirectory(t, dir, privateDirectory)
		path := filepath.Join(dir, "a.sock")
		listener, err := listenAgentSocket(path)
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		checkAgentSocketPermissions(t, path)
		conn, err := net.DialTimeout("unix", path, 5*time.Second)
		if err != nil {
			t.Fatalf("listener account could not connect: %v", err)
		}
		conn.Close()
		code, err := runAgentProbeClient(exe, work, user, password, clientSID.String(), path)
		if err != nil {
			t.Fatal(err)
		}
		if code != agentProbeDialError|uint32(windows.WSAEACCES) {
			t.Fatalf("expected WSAEACCES from the Agent listener, probe exit code %#x", code)
		}
		t.Log("listener account connected; Agent listener refused probe account with WSAEACCES (10013)")
	})
}

func agentProbeConnect(path, expectedSID string) int {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil || user.User.Sid.String() != expectedSID {
		return 2
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return 2
	}
	for _, group := range groups.AllGroups() {
		if group.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			return 2
		}
	}
	conn, err := net.DialTimeout("unix", path, 5*time.Second)
	if err == nil {
		conn.Close()
		return 0
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno > 0 && errno <= 0xffff {
		return agentProbeDialError | int(errno)
	}
	return 3
}

func runAgentProbeClient(exe, work, user, password, sid, socket string) (uint32, error) {
	create := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateProcessWithLogonW")
	command := windows.ComposeCommandLine([]string{exe, "-test.run=^TestWindowsAgentUnixSocketProbe$"})
	var args [6]*uint16
	for i, value := range []string{user, ".", password, exe, command, work} {
		arg, err := windows.UTF16PtrFromString(value)
		if err != nil {
			return 0, err
		}
		args[i] = arg
	}
	var environment []uint16
	for _, entry := range []string{"AMBI_AGENT_PROBE_PATH=" + socket, "AMBI_AGENT_PROBE_SID=" + sid, "SystemRoot=" + os.Getenv("SystemRoot")} {
		value, err := windows.UTF16FromString(entry)
		if err != nil {
			return 0, err
		}
		environment = append(environment, value...)
	}
	environment = append(environment, 0)
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	var process windows.ProcessInformation
	const logonWithProfile = 0x00000001
	ok, _, err := create.Call(
		uintptr(unsafe.Pointer(args[0])), uintptr(unsafe.Pointer(args[1])), uintptr(unsafe.Pointer(args[2])), logonWithProfile,
		uintptr(unsafe.Pointer(args[3])), uintptr(unsafe.Pointer(args[4])), windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW,
		uintptr(unsafe.Pointer(&environment[0])), uintptr(unsafe.Pointer(args[5])),
		uintptr(unsafe.Pointer(&startup)), uintptr(unsafe.Pointer(&process)))
	if ok == 0 {
		return 0, fmt.Errorf("CreateProcessWithLogonW: %w", err)
	}
	defer windows.CloseHandle(process.Thread)
	defer windows.CloseHandle(process.Process)
	status, err := windows.WaitForSingleObject(process.Process, 30_000)
	if err != nil {
		return 0, fmt.Errorf("waiting for probe process: %w", err)
	}
	if status == uint32(windows.WAIT_TIMEOUT) {
		windows.TerminateProcess(process.Process, 1)
		return 0, errors.New("probe process timed out")
	}
	var code uint32
	err = windows.GetExitCodeProcess(process.Process, &code)
	return code, err
}

func agentProbeOpen(t *testing.T, path string, access uint32) windows.Handle {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	// Open the AF_UNIX reparse point itself, or the directory when probing a
	// parent. Share all access with the listener's filesystem handle.
	handle, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatalf("open %q for security information: %v", path, err)
	}
	return handle
}

func agentProbeSecurity(t *testing.T, path string) *windows.SECURITY_DESCRIPTOR {
	t.Helper()
	handle := agentProbeOpen(t, path, windows.READ_CONTROL)
	defer windows.CloseHandle(handle)
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read security descriptor for %q: %v", path, err)
	}
	return sd
}

func agentProbeMakeDirectory(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	attributes := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	if err := windows.CreateDirectory(name, &attributes); err != nil {
		t.Fatalf("create probe directory %q: %v", path, err)
	}
}

func agentProbeSetDACL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	handle := agentProbeOpen(t, path, windows.READ_CONTROL|windows.WRITE_DAC)
	defer windows.CloseHandle(handle)
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatalf("set DACL on %q: %v", path, err)
	}
}
