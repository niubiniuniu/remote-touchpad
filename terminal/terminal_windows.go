/*
 *    Copyright (c) 2018-2019 Unrud <unrud@outlook.com>
 *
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
 *
 *    You should have received a copy of the GNU General Public License
 *    along with Remote-Touchpad.  If not, see <http://www.gnu.org/licenses/>.
 */

package terminal

import (
	"log"
	"os"
	"syscall"
	"unsafe"
)

const (
	enableProcessedOuput            uint32 = 0x1
	enableWrapAtEolOutput           uint32 = 0x2
	enableVirtualTerminalProcessing uint32 = 0x4
)

var (
	kernel32DLL          = syscall.NewLazyDLL("kernel32.dll")
	setConsoleModeProc   = kernel32DLL.NewProc("SetConsoleMode")
	setConsoleTitleProc  = kernel32DLL.NewProc("SetConsoleTitleW")
	getConsoleWindowProc = kernel32DLL.NewProc("GetConsoleWindow")
	attachConsoleProc    = kernel32DLL.NewProc("AttachConsole")
	errorMessageBoxProc  = syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
)

const attachParentProcess = ^uintptr(0) // (DWORD)-1

// Modified: the release exe is built as a GUI program (no console
// window on double click). SetupConsole reports whether there is a
// console to print to anyway: either the exe was built as a console
// program, or it was started from cmd/PowerShell, whose console is
// then used for output.
func SetupConsole() bool {
	if hwnd, _, _ := getConsoleWindowProc.Call(); hwnd != 0 {
		return true
	}
	if r, _, _ := attachConsoleProc.Call(attachParentProcess); r == 0 {
		return false
	}
	if out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
		os.Stdout = out
		os.Stderr = out
		log.SetOutput(out)
	}
	return true
}

// ShowError shows message in a message box, for errors that would be
// lost without a console.
func ShowError(title, message string) {
	const mbIconError = 0x10
	showMessageBox(title, message, mbIconError)
}

// ShowInfo shows message in a message box.
func ShowInfo(title, message string) {
	const mbIconInformation = 0x40
	showMessageBox(title, message, mbIconInformation)
}

// Confirm asks a yes/no question; "否" is the default.
func Confirm(title, message string) bool {
	const mbYesNo, mbIconQuestion, mbDefButton2, idYes = 0x4, 0x20, 0x100, 6
	return showMessageBox(title, message, mbYesNo|mbIconQuestion|mbDefButton2) == idYes
}

func showMessageBox(title, message string, flags uintptr) uintptr {
	r, _, _ := errorMessageBoxProc.Call(0,
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(message))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(title))),
		flags)
	return r
}

func SupportsColor(fd uintptr) bool {
	r, _, _ := setConsoleModeProc.Call(fd, uintptr(enableProcessedOuput|
		enableWrapAtEolOutput|enableVirtualTerminalProcessing))
	return r != 0
}

func SetTitle(title string) bool {
	r, _, _ := setConsoleTitleProc.Call(
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(title))))
	return r != 0
}
