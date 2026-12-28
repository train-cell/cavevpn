package windows

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	wlanapi   = windows.NewLazySystemDLL("wlanapi.dll")
	wlanOpen  = wlanapi.NewProc("WlanOpenHandle")
	wlanClose = wlanapi.NewProc("WlanCloseHandle")
	wlanQuery = wlanapi.NewProc("WlanQueryInterface")
	wlanFree  = wlanapi.NewProc("WlanFreeMemory")
)

// wifiNetwork asks for the current network. Windows may refuse, because the name
// tells where the computer is. Then the name stays empty.
func wifiNetwork(card *windows.GUID) (name string, secured *bool) {
	if wlanOpen.Find() != nil { // servers have no Wi-Fi service
		return "", nil
	}
	var version uint32
	var h windows.Handle
	if r, _, _ := wlanOpen.Call(2, 0, uintptr(unsafe.Pointer(&version)), uintptr(unsafe.Pointer(&h))); r != 0 {
		return "", nil
	}
	defer wlanClose.Call(uintptr(h), 0)
	const currentConnection = 7
	var size uint32
	var data *byte
	if r, _, _ := wlanQuery.Call(uintptr(h), uintptr(unsafe.Pointer(card)), currentConnection, 0,
		uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&data)), 0); r != 0 || data == nil {
		return "", nil
	}
	defer wlanFree.Call(uintptr(unsafe.Pointer(data)))
	return parseWifi(unsafe.Slice(data, size))
}
