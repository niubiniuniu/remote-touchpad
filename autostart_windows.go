/*
 *    This file is part of Remote-Touchpad.
 *
 *    Remote-Touchpad is free software: you can redistribute it and/or modify
 *    it under the terms of the GNU General Public License as published by
 *    the Free Software Foundation, either version 3 of the License, or
 *    (at your option) any later version.
 *
 *    Remote-Touchpad is distributed in the hope that it will be useful,
 *    but WITHOUT ANY WARRANTY; without even the implied warranty of
 *    MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 *    GNU General Public License for more details.
 */

// Start with Windows, for the current user, via
// HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Run.
// Windows starts it normally at logon; the program then asks for
// administrator rights itself (UAC prompt), see elevate_windows.go.

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	autostartKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartValue = "RemoteTouchpad"
	// Added to the registered command: on boot the network may not be
	// ready yet, so wait for a LAN address before showing it.
	waitNetworkFlag = "-wait-network"
)

var (
	advapi32DLL         = syscall.NewLazyDLL("advapi32.dll")
	procRegCreateKeyExW = advapi32DLL.NewProc("RegCreateKeyExW")
	procRegSetValueExW  = advapi32DLL.NewProc("RegSetValueExW")
	procRegDeleteValueW = advapi32DLL.NewProc("RegDeleteValueW")
)

func autostartSupported() bool { return true }

func openRunKey(access uint32) (syscall.Handle, error) {
	var key syscall.Handle
	r, _, _ := procRegCreateKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(autostartKey))),
		0, 0, 0, uintptr(access), 0,
		uintptr(unsafe.Pointer(&key)), 0)
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return key, nil
}

func autostartEnabled() bool {
	key, err := openRunKey(syscall.KEY_QUERY_VALUE)
	if err != nil {
		return false
	}
	defer syscall.RegCloseKey(key)
	var typ, size uint32
	err = syscall.RegQueryValueEx(key, syscall.StringToUTF16Ptr(autostartValue),
		nil, &typ, nil, &size)
	return err == nil
}

// autostartCommand is this exe with the arguments it was started with,
// minus -autostart and internal flags, plus -wait-network.
func autostartCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	command := syscall.EscapeArg(exe)
	if args := commandLineArgs(os.Args[1:], "autostart", "https", waitNetworkFlag, elevatedRelaunchFlag); args != "" {
		command += " " + args
	}
	return command + " " + waitNetworkFlag, nil
}

func setAutostart(enable bool) error {
	key, err := openRunKey(syscall.KEY_SET_VALUE)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(key)
	name := uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(autostartValue)))
	if !enable {
		r, _, _ := procRegDeleteValueW.Call(uintptr(key), name)
		if r != 0 && syscall.Errno(r) != syscall.ERROR_FILE_NOT_FOUND {
			return syscall.Errno(r)
		}
		return nil
	}
	command, err := autostartCommand()
	if err != nil {
		return err
	}
	data := syscall.StringToUTF16(command)
	r, _, _ := procRegSetValueExW.Call(uintptr(key), name, 0, syscall.REG_SZ,
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}
