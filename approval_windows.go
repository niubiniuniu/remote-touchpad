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

package main

import (
	"context"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	approvalUser32   = syscall.NewLazyDLL("user32.dll")
	procMessageBoxW  = approvalUser32.NewProc("MessageBoxW")
	procMessageBeep  = approvalUser32.NewProc("MessageBeep")
	procFindWindowW  = approvalUser32.NewProc("FindWindowW")
	procPostMessageW = approvalUser32.NewProc("PostMessageW")
)

const (
	mbYesNo         = 0x00000004
	mbIconQuestion  = 0x00000020
	mbDefButton2    = 0x00000100 // "否" is the default: a stray Enter denies
	mbSetForeground = 0x00010000
	mbTopmost       = 0x00040000
	mbOK            = 0x00000000
	idYes           = 6
	idNo            = 7
	wmCommand       = 0x0111
	dialogClass     = "#32770"
)

// windowsApprover asks with a message box per request. Each box has a
// unique title, so it can be found and closed when the request ends.
type windowsApprover struct{}

func newPlatformApprover() approver { return windowsApprover{} }

func (windowsApprover) Approve(ctx context.Context, req approvalRequest) bool {
	title := fmt.Sprintf("%s 授权申请 #%d", prettyAppName, req.ID)
	name := ""
	if req.Name != "" {
		name = fmt.Sprintf("    名字：%s\r\n", req.Name)
	}
	text := fmt.Sprintf("有手机申请控制这台电脑：\r\n\r\n"+
		"    核对码：%s    （请和手机上显示的核对）\r\n"+
		"%s"+
		"    设备：%s\r\n"+
		"    IP：%s\r\n\r\n"+
		"点“是”允许，点“否”拒绝。\r\n%d 秒内不处理会自动拒绝。",
		req.Code, name, req.Device, req.IP, int(approvalTimeout.Seconds()))

	result := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		r, _, _ := procMessageBoxW.Call(0,
			uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(text))),
			uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(title))),
			mbYesNo|mbIconQuestion|mbDefButton2|mbSetForeground|mbTopmost)
		result <- r == idYes
	}()
	procMessageBeep.Call(mbOK)

	select {
	case ok := <-result:
		return ok
	case <-ctx.Done():
		// Press "否" for the user. The box may not exist yet, so retry.
		titlePtr := uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(title)))
		classPtr := uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(dialogClass)))
		for range 30 {
			if hwnd, _, _ := procFindWindowW.Call(classPtr, titlePtr); hwnd != 0 {
				procPostMessageW.Call(hwnd, wmCommand, idNo, 0)
			}
			select {
			case <-result:
				return false
			case <-time.After(100 * time.Millisecond):
			}
		}
		return false
	}
}
