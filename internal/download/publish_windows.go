package download

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func publishNew(root *os.Root, stage, target string) error {
	parent, err := root.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	dir := windows.Handle(parent.Fd())
	oldName, err := windows.NewNTUnicodeString(filepath.Base(stage))
	if err != nil {
		return err
	}
	object := windows.OBJECT_ATTRIBUTES{RootDirectory: dir, ObjectName: oldName, Attributes: windows.OBJ_DONT_REPARSE}
	object.Length = uint32(unsafe.Sizeof(object))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, windows.DELETE|windows.SYNCHRONIZE, &object, &status, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return windowsError(err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	newName, err := windows.UTF16FromString(filepath.Base(target))
	if err != nil {
		return err
	}
	// FILE_RENAME_INFORMATION uses a variable-size UTF-16 name relative to the directory handle.
	info := struct {
		ReplaceIfExists byte
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [256]uint16
	}{RootDirectory: dir, FileNameLength: uint32((len(newName) - 1) * 2)}
	if len(newName) > len(info.FileName) {
		return windows.ERROR_FILENAME_EXCED_RANGE
	}
	copy(info.FileName[:], newName)
	size := uint32(unsafe.Offsetof(info.FileName)) + info.FileNameLength
	return windowsError(windows.NtSetInformationFile(handle, &status, (*byte)(unsafe.Pointer(&info)), size, windows.FileRenameInformation))
}

func windowsError(err error) error {
	if status, ok := err.(windows.NTStatus); ok {
		return status.Errno()
	}
	return err
}
