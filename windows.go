//go:build windows

package main

import (
	"golang.org/x/sys/windows"
	"net"
	"unsafe"
)

// Restrict LAN sharing to Wi-Fi and Ethernet, excluding VPN/tunnel adapters.
func lanAdapter(dev net.Interface) bool {
	size := uint32(16 * 1024)
	for tries := 0; tries < 3; tries++ {
		buf := make([]byte, size)
		head := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET, 0, 0, head, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return false
		}
		for a := head; a != nil; a = a.Next {
			if int(a.IfIndex) == dev.Index {
				return a.IfType == 6 || a.IfType == 71
			}
		}
		break
	}
	return false
}
func showWindow(address string) {
	url, err := windows.UTF16PtrFromString(address)
	if err == nil {
		_ = windows.ShellExecute(0, nil, url, nil, nil, windows.SW_SHOWNORMAL)
	}
}
