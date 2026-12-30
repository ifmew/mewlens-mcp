package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func profileRoot() string {
	if dir, err := os.UserCacheDir(); err == nil {
		return dir
	}
	// Some stdio launchers filter the child environment.
	if dir, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil {
		return dir
	}
	return "." // rejected by the absolute-path check
}

func lockProfile(name string) (*os.File, error) {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, errStore
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err == windows.ERROR_SHARING_VIOLATION {
		return nil, errBusy
	}
	if err != nil {
		return nil, errStore
	}
	return os.NewFile(uintptr(h), name), nil
}

// User-scoped DPAPI, no machine-wide flag or interactive prompt.
func seal(raw []byte) ([]byte, error)    { return protect(raw, false) }
func unseal(data []byte) ([]byte, error) { return protect(data, true) }
func protect(data []byte, decrypt bool) ([]byte, error) {
	if len(data) == 0 || len(data) > 32<<10 {
		return nil, errStore
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if decrypt {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, errStore
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	buf := unsafe.Slice(out.Data, int(out.Size))
	defer clear(buf)
	return append([]byte(nil), buf...), nil
}
