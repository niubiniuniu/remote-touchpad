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

// Modified: always run as administrator. Windows ignores input sent to
// elevated windows (Task Manager, installers, admin tools) from a normal
// process; elevated, the phone can control them too.

package main

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

const (
	tokenElevationClass = 20 // TokenElevation
	swShowNormal        = 1
	// Marks the restarted process, so a failed elevation can't loop.
	elevatedRelaunchFlag = "-elevated-relaunch"
)

var (
	procShellExecuteW = shell32DLL.NewProc("ShellExecuteW")
	errNotElevated    = errors.New("not elevated")
)

func isElevated() bool {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	var elevation uint32
	var size uint32
	err = syscall.GetTokenInformation(token, tokenElevationClass,
		(*byte)(unsafe.Pointer(&elevation)), uint32(unsafe.Sizeof(elevation)), &size)
	return err == nil && elevation != 0
}

// commandLineArgs quotes args for a Windows command line, leaving out
// the flags in drop (see filterArgs).
func commandLineArgs(args []string, drop ...string) string {
	var parts []string
	for _, arg := range filterArgs(args, drop...) {
		parts = append(parts, syscall.EscapeArg(arg))
	}
	return strings.Join(parts, " ")
}

// ensureElevated returns nil if this process runs as administrator.
// Otherwise it starts this program again as administrator (Windows asks
// with a UAC prompt) and returns errRelaunched, or an error if that
// failed or was refused.
func ensureElevated() error {
	if isElevated() {
		return nil
	}
	for _, arg := range os.Args[1:] {
		if strings.TrimLeft(arg, "-") == strings.TrimLeft(elevatedRelaunchFlag, "-") {
			return errNotElevated // restarted, but still not elevated
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	params := commandLineArgs(os.Args[1:], elevatedRelaunchFlag)
	if params != "" {
		params += " "
	}
	params += elevatedRelaunchFlag
	cwd, _ := os.Getwd()
	r, _, _ := procShellExecuteW.Call(0,
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("runas"))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(exe))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(params))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(cwd))),
		swShowNormal)
	if r <= 32 { // e.g. the user clicked "否"
		return errNotElevated
	}
	return errRelaunched
}

var errRelaunched = errors.New("restarted as administrator")
