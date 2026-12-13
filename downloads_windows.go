/*
 *    This file is part of Remote-Touchpad.
 *
 *    Remote-Touchpad is free software: you can redistribute it and/or modify
 *    it under the terms of the GNU General Public License as published by
 *    the Free Software Foundation, either version 3 of the License, or
 *    (at your option) any later version.
 */

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	shell32DLL               = syscall.NewLazyDLL("shell32.dll")
	ole32DLL                 = syscall.NewLazyDLL("ole32.dll")
	procSHGetKnownFolderPath = shell32DLL.NewProc("SHGetKnownFolderPath")
	procCoTaskMemFree        = ole32DLL.NewProc("CoTaskMemFree")
	folderIDDownloads        = syscall.GUID{
		Data1: 0x374DE290, Data2: 0x123F, Data3: 0x4565,
		Data4: [8]byte{0x91, 0x64, 0x39, 0xC4, 0x92, 0x5E, 0x46, 0x7B},
	}
)

// downloadsDir is the user's Downloads folder, also when it was moved
// (e.g. to D:\).
func downloadsDir() (string, error) {
	var ptr *uint16
	r, _, _ := procSHGetKnownFolderPath.Call(
		uintptr(unsafe.Pointer(&folderIDDownloads)), 0, 0,
		uintptr(unsafe.Pointer(&ptr)))
	if r == 0 && ptr != nil {
		defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(ptr)))
		return windowsString(ptr), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Downloads"), nil
}

func windowsString(p *uint16) string {
	var s []uint16
	for ptr := unsafe.Pointer(p); ; ptr = unsafe.Add(ptr, 2) {
		c := *(*uint16)(ptr)
		if c == 0 {
			break
		}
		s = append(s, c)
	}
	return syscall.UTF16ToString(s)
}

// markFromInternet adds the "downloaded from the internet" mark that
// browsers add, so Windows warns before running a received program.
// Fails silently where alternate data streams aren't supported (FAT).
func markFromInternet(path string) {
	os.WriteFile(path+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o644)
}

// openInFolder opens Explorer with the file selected.
func openInFolder(path string) {
	cmd := exec.Command("explorer.exe")
	// Explorer wants exactly /select,"path"; Go's quoting differs.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + path + `"`}
	cmd.Start()
	go cmd.Wait()
}
