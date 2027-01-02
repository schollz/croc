package receivefs

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func publicationUnsupported(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) || errors.Is(err, windows.ERROR_NOT_SUPPORTED)
}

func (r *Root) publishAfterLinkError(staged, destination string, linkErr error) error {
	parent := filepath.Dir(staged)
	if !publicationUnsupported(linkErr) || parent != filepath.Dir(destination) {
		return linkErr
	}

	// exFAT rejects hard links. Pin the common parent through os.Root so
	// neither name is resolved through a potentially replaced directory.
	dir, err := r.root.Open(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	err = renameNoReplace(windows.Handle(dir.Fd()), filepath.Base(staged), windows.Handle(dir.Fd()), filepath.Base(destination))
	if err != nil {
		if status, ok := err.(windows.NTStatus); ok {
			err = status.Errno()
		}
		return &os.LinkError{Op: "rename", Old: staged, New: destination, Err: err}
	}
	return nil
}

// renameNoReplace moves a regular file between two pinned directories. It fails
// if the destination name exists or the source is itself a link.
func renameNoReplace(fromParent windows.Handle, from string, toParent windows.Handle, to string) error {
	name, err := windows.NewNTUnicodeString(from)
	if err != nil {
		return err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: fromParent, ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var file windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&file, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, &attrs, &status, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(file)
	var stat windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(file, &stat); err != nil {
		return err
	}
	if stat.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("refusing to publish a staged link")
	}

	// FILE_RENAME_INFORMATION with ReplaceIfExists cleared makes a late
	// destination a conflict. FileNameLength excludes the UTF-16 terminator.
	var info struct {
		ReplaceIfExists byte
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [256]uint16
	}
	target, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	if len(target) > len(info.FileName) {
		return windows.ERROR_FILENAME_EXCED_RANGE
	}
	info.RootDirectory = toParent
	info.FileNameLength = uint32(len(target)-1) * 2
	copy(info.FileName[:], target)
	return windows.NtSetInformationFile(file, &status, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), windows.FileRenameInformation)
}
