//go:build !windows

package main

import (
	"net"
	"os"
)

func profileRoot() string                  { return "" }
func lockProfile(string) (*os.File, error) { return nil, errStore }
func seal([]byte) ([]byte, error)          { return nil, errStore }
func unseal([]byte) ([]byte, error)        { return nil, errStore }

func lanAdapter(dev net.Interface) bool { return dev.Flags&net.FlagBroadcast != 0 }
func showWindow(address string)         {}
