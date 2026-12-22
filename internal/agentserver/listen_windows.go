//go:build windows

package agentserver

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The socket DACL restricts access before Accept on Windows.
func agentPeerAllowed(net.Conn) bool { return true }

func listenAgentSocket(path string) (net.Listener, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket path: %w", err)
	}
	directory, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket parent directory: %w", err)
	}
	path = filepath.Join(directory, filepath.Base(path))
	const maxPathBytes = windows.UNIX_PATH_MAX - 1 // Reserve one byte for NUL.
	if len(path) > maxPathBytes {
		return nil, fmt.Errorf("agentserver: agent socket path is %d bytes, maximum is %d UTF-8 bytes: %q", len(path), maxPathBytes, path)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket: read current user SID: %w", err)
	}
	owner := user.User.Sid
	directoryName, err := windows.UTF16PtrFromString(directory)
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket parent directory %q: %w", directory, err)
	}
	// Keep the checked directory open while binding and protecting its socket.
	dirHandle, err := windows.CreateFile(directoryName, windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket parent directory %q: %w", directory, err)
	}
	defer func() { _ = windows.CloseHandle(dirHandle) }()
	sd, err := windows.GetSecurityInfo(dirHandle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err == nil {
		err = validateWindowsAgentDirectory(sd, owner)
	}
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket parent directory %q: %w", directory, err)
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("agentserver: agent socket: remove stale socket: %w", err)
		}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	if err := protectWindowsAgentSocket(path, owner); err != nil {
		listener.SetUnlinkOnClose(false)
		closeErr := listener.Close()
		removeErr := os.Remove(path)
		if errors.Is(removeErr, os.ErrNotExist) {
			removeErr = nil
		}
		return nil, fmt.Errorf("agentserver: agent socket: protect DACL on %q: %w", path, errors.Join(err, closeErr, removeErr))
	}
	return &onceCloseListener{Listener: listener}, nil
}

// validateWindowsAgentDirectory checks both grants on the directory and
// grants that bind can inherit onto the socket file.
func validateWindowsAgentDirectory(sd *windows.SECURITY_DESCRIPTOR, user *windows.SID) error {
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !owner.Equals(user) {
		return errors.New("must be owned by the current user")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return errors.New("must have a non-NULL DACL")
	}
	var inheritsGrant bool
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		fileInherits := ace.Header.AceFlags&windows.OBJECT_INHERIT_ACE != 0
		if !fileInherits && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue // This ACE only affects subdirectories.
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if !sid.Equals(user) && !sid.IsWellKnown(windows.WinLocalSystemSid) && !sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
				return fmt.Errorf("DACL grants access to %s; only the current user, SYSTEM and Administrators are allowed", sid)
			}
			inheritsGrant = inheritsGrant || (fileInherits && ace.Mask != 0)
		default:
			return fmt.Errorf("DACL has unsupported ACE type %d", ace.Header.AceType)
		}
	}
	if !inheritsGrant {
		// With no inheritable grant the file may use the token's default DACL.
		return errors.New("DACL must grant inheritable file access to the current user, SYSTEM or Administrators")
	}
	return nil
}

func protectWindowsAgentSocket(path string, user *windows.SID) error {
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;SY)", user))
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// Set the DACL on the AF_UNIX reparse point itself.
	handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
