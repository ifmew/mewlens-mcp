//go:build !windows

package main

import "net"

func lanAdapter(dev net.Interface) bool { return dev.Flags&net.FlagBroadcast != 0 }
func showWindow(address string)         {}
