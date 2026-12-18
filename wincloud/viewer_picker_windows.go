//go:build windows && amd64

package wincloud

import (
	"golang.org/x/sys/windows"
	"runtime"
	"unsafe"
)

type viewerOpenFile struct {
	size                           uint32
	owner, instance                uintptr
	filter, custom                 *uint16
	maxCustom, index               uint32
	file                           *uint16
	maxFile                        uint32
	titleBuf                       *uint16
	maxTitle                       uint32
	dir, title                     *uint16
	flags                          uint32
	offset, ext                    uint16
	def                            *uint16
	data, hook, template, reserved uintptr
	reservedFlags, ex              uint32
}

func chooseViewerJSON(owner uintptr, lang previewLanguage) string {
	file := make([]uint16, 32768)
	filter := []uint16{'J', 'S', 'O', 'N', 0, '*', '.', 'j', 's', 'o', 'n', 0, 0}
	o := viewerOpenFile{owner: owner, title: trayUTF(lang.pick("Google OAuth · Tệp JSON cho ứng dụng máy tính", "Google OAuth · Desktop client JSON")), filter: &filter[0], index: 1, file: &file[0], maxFile: uint32(len(file)), flags: 0x80000 | 0x1000 | 0x800 | 8}
	o.size = uint32(unsafe.Sizeof(o))
	ok, _, _ := windows.NewLazySystemDLL("comdlg32.dll").NewProc("GetOpenFileNameW").Call(uintptr(unsafe.Pointer(&o)))
	runtime.KeepAlive(o)
	if ok == 0 {
		return ""
	}
	return windows.UTF16ToString(file)
}
