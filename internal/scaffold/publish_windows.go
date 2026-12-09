package scaffold

import (
	"errors"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openWorkingDir(dir *os.Root) (*os.File, string, error) {
	held, err := dir.Open(".")
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = held.Close() }()
	// An empty relative NT name reopens the same directory. Omitting delete
	// sharing pins it while the child uses its resolved path.
	f, err := openPinnedDirectory(held, "", windows.FILE_GENERIC_READ)
	if err != nil {
		return nil, "", err
	}
	path, err := workingPath(f)
	if err != nil {
		_ = f.Close()
		return nil, "", err
	}
	return f, path, nil
}

func workingPath(f *os.File) (string, error) {
	buf := make([]uint16, 260)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if n < uint32(len(buf)) {
			path := windows.UTF16ToString(buf[:n])
			if tail, ok := strings.CutPrefix(path, `\\?\UNC\`); ok {
				return `\\` + tail, nil
			}
			return strings.TrimPrefix(path, `\\?\`), nil
		}
		buf = make([]uint16, n+1)
	}
}

// A single relative component keeps acquisition anchored to the open parent.
// FILE_OPEN_REPARSE_POINT opens a replacement link itself for the identity check.
func openPinnedDirectory(p *os.File, name string, access uint32) (*os.File, error) {
	child, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(p.Fd()), ObjectName: child, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, &attrs, &windows.IO_STATUS_BLOCK{}, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN,
		windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open directory", Path: name, Err: winError(err)}
	}
	return os.NewFile(uintptr(h), name), nil
}

func finishCandidate(parent, dir *os.Root, name, target string) error {
	p, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = p.Close() }()
	f, err := openPinnedDirectory(p, name, windows.DELETE|windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return err
	}
	h := windows.Handle(f.Fd())
	var ioStatus windows.IO_STATUS_BLOCK
	defer func() { _ = f.Close() }()
	if err := checkDirectoryHandle(f, dir); err != nil {
		return err
	}
	if target == "" {
		flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS)
		err := windows.NtSetInformationFile(h, &ioStatus, (*byte)(unsafe.Pointer(&flags)), 4, windows.FileDispositionInformationEx)
		return winError(err)
	}
	dest, err := windows.UTF16FromString(target)
	if err != nil {
		return err
	}
	// FILE_RENAME_INFORMATION refers to a single component of the held parent.
	var rename struct {
		ReplaceIfExists uint32
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [256]uint16
	}
	if len(dest)-1 > len(rename.FileName) {
		return windows.ERROR_FILENAME_EXCED_RANGE
	}
	rename.RootDirectory = windows.Handle(p.Fd())
	rename.FileNameLength = uint32(2 * (len(dest) - 1))
	copy(rename.FileName[:], dest)
	err = windows.NtSetInformationFile(h, &ioStatus, (*byte)(unsafe.Pointer(&rename)), uint32(unsafe.Sizeof(rename)), windows.FileRenameInformation)
	if err != nil {
		return &os.LinkError{Op: "publish", Old: name, New: target, Err: winError(err)}
	}
	return syncDirectoryHandle(p)
}

func winError(err error) error {
	var status windows.NTStatus
	if errors.As(err, &status) {
		return status.Errno()
	}
	return err
}

// SyncDirectory flushes the held NTFS directory after a journal update.
func SyncDirectory(r *os.Root, path string) error {
	f, err := r.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return syncDirectoryHandle(f)
}

func syncDirectoryHandle(f *os.File) error {
	// FlushFileBuffers requires a handle opened for writing. os.OpenFile with
	// O_WRONLY requests FILE_NON_DIRECTORY_FILE, so reopen the held directory.
	w, err := openPinnedDirectory(f, "", windows.FILE_GENERIC_WRITE)
	if err != nil {
		return err
	}
	return errors.Join(w.Sync(), w.Close())
}
