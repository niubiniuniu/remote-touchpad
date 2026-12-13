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

// Modified: draws the QR code in a native window with plain GDI
// rectangles. The console version is built from block characters
// (█ ▀ ▄), which many console fonts (e.g. on Chinese Windows or
// machines without a display driver) render wrongly.

package terminal

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	user32DLL  = syscall.NewLazyDLL("user32.dll")
	gdi32DLL   = syscall.NewLazyDLL("gdi32.dll")
	shell32DLL = syscall.NewLazyDLL("shell32.dll")

	procRegisterClassExW    = user32DLL.NewProc("RegisterClassExW")
	procCreateWindowExW     = user32DLL.NewProc("CreateWindowExW")
	procDefWindowProcW      = user32DLL.NewProc("DefWindowProcW")
	procGetMessageW         = user32DLL.NewProc("GetMessageW")
	procTranslateMessage    = user32DLL.NewProc("TranslateMessage")
	procDispatchMessageW    = user32DLL.NewProc("DispatchMessageW")
	procBeginPaint          = user32DLL.NewProc("BeginPaint")
	procEndPaint            = user32DLL.NewProc("EndPaint")
	procGetClientRect       = user32DLL.NewProc("GetClientRect")
	procFillRect            = user32DLL.NewProc("FillRect")
	procDrawTextW           = user32DLL.NewProc("DrawTextW")
	procLoadCursorW         = user32DLL.NewProc("LoadCursorW")
	procLoadIconW           = user32DLL.NewProc("LoadIconW")
	procGetSystemMetrics    = user32DLL.NewProc("GetSystemMetrics")
	procSetProcessDPIAware  = user32DLL.NewProc("SetProcessDPIAware")
	procSetForegroundWindow = user32DLL.NewProc("SetForegroundWindow")
	procPostQuitMessage     = user32DLL.NewProc("PostQuitMessage")
	procDestroyWindow       = user32DLL.NewProc("DestroyWindow")
	procQRMessageBoxW       = user32DLL.NewProc("MessageBoxW")
	procInvalidateRect      = user32DLL.NewProc("InvalidateRect")
	procSetCursor           = user32DLL.NewProc("SetCursor")
	procGetCursorPos        = user32DLL.NewProc("GetCursorPos")
	procScreenToClient      = user32DLL.NewProc("ScreenToClient")

	procGetStockObject = gdi32DLL.NewProc("GetStockObject")
	procCreateFontW    = gdi32DLL.NewProc("CreateFontW")
	procSelectObject   = gdi32DLL.NewProc("SelectObject")
	procDeleteObject   = gdi32DLL.NewProc("DeleteObject")
	procSetBkMode      = gdi32DLL.NewProc("SetBkMode")
	procSetTextColor   = gdi32DLL.NewProc("SetTextColor")
	procGetTextExtent  = gdi32DLL.NewProc("GetTextExtentPoint32W")

	procExtractIconW = shell32DLL.NewProc("ExtractIconW")

	procGetModuleHandleW = kernel32DLL.NewProc("GetModuleHandleW")
)

const (
	wmDestroy    = 0x0002
	wmClose      = 0x0010
	wmSetCursor  = 0x0020
	wmLButtonUp  = 0x0202
	htClient     = 1
	idcHand      = 32649
	wmPaint      = 0x000F
	wmEraseBkgnd = 0x0014

	csVRedraw = 0x0001
	csHRedraw = 0x0002

	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000

	smCxScreen = 0
	smCyScreen = 1

	whiteBrush = 0
	blackBrush = 4

	idcArrow       = 32512
	idiApplication = 32512

	dtLeft        = 0x0000
	dtCenter      = 0x0001
	dtVCenter     = 0x0004
	dtSingleLine  = 0x0020
	dtNoPrefix    = 0x0800
	dtEndEllipsis = 0x8000

	bkTransparent    = 1
	fwNormal         = 400
	fwBold           = 700
	defaultCharset   = 1
	cleartypeQuality = 5
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type winPoint struct {
	X, Y int32
}

type winMsg struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       winPoint
	LPrivate uint32
}

type winPaintStruct struct {
	Hdc         uintptr
	FErase      int32
	RcPaint     winRect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type winWndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

// State of the single QR window (only touched on its own thread).
var (
	qrWinBits  [][]bool
	qrWinRuns  []qrRun
	qrWinOpts  QRWindowOptions
	qrWinTitle = "在手机浏览器地址栏输入："
	qrWinLabel = "验证码"
	qrWinSub   = "输入验证码直接连接；没有验证码可点“申请授权”，由电脑确认"
	qrWinHint  = "也可以扫码直接连接 · 关闭此窗口会退出程序"
	// Where the autostart switch was last painted, for clicks.
	qrWinToggleRects []winRect // one per qrWinOpts.Toggles
	qrWinHwnd        uintptr
	// Last received file: text and click action, and where it was painted.
	qrWinStatus      string
	qrWinStatusClick func()
	qrWinStatusRect  winRect
	// Guards qrWinBits, qrWinRuns, qrWinOpts.Code and .URL, which
	// UpdateQRWindow changes from other goroutines.
	qrWinMu sync.Mutex
)

// ShowReceivedFile shows text (about a received file) at the bottom of
// the window; clicking it calls onClick. Safe from any goroutine.
func ShowReceivedFile(text string, onClick func()) {
	qrWinMu.Lock()
	qrWinStatus = text
	qrWinStatusClick = onClick
	hwnd := qrWinHwnd
	qrWinMu.Unlock()
	if hwnd != 0 {
		procInvalidateRect.Call(hwnd, 0, 0)
	}
}

func inRect(x, y int32, r winRect) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

// qrWinStatusHit returns the click action if (x, y) is on the status line.
func qrWinStatusHit(x, y int32) func() {
	qrWinMu.Lock()
	defer qrWinMu.Unlock()
	if qrWinStatusClick != nil && inRect(x, y, qrWinStatusRect) {
		return qrWinStatusClick
	}
	return nil
}

// UpdateQRWindow shows a new access code and QR code URL, e.g. after
// the old code was used. Safe to call from any goroutine.
func UpdateQRWindow(code, url string) error {
	bits, err := generateQRBits(url)
	if err != nil {
		return err
	}
	qrWinMu.Lock()
	qrWinBits = bits
	qrWinRuns = qrRuns(bits)
	qrWinOpts.Code = code
	qrWinOpts.URL = url
	hwnd := qrWinHwnd
	qrWinMu.Unlock()
	if hwnd != 0 {
		procInvalidateRect.Call(hwnd, 0, 0)
	}
	return nil
}

const qrWinCloseQuestion = "关闭后程序会退出，手机将无法再控制这台电脑。\r\n\r\n确定退出吗？"

// ShowQRWindow opens a window that shows the address to type on the
// phone and the access code in large letters, and a QR code. It
// returns right away; the window runs on its own thread. It is the
// program's main window: after the user confirms closing it, OnExit is
// called.
func ShowQRWindow(o QRWindowOptions) error {
	bits, err := generateQRBits(o.URL)
	if err != nil {
		return err
	}
	qrWinMu.Lock()
	qrWinBits = bits
	qrWinRuns = qrRuns(bits)
	qrWinOpts = o
	qrWinMu.Unlock()
	title := o.Title
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		hwnd, err := createQRWindow(title)
		result <- err
		if err != nil {
			return
		}
		qrWinMu.Lock()
		qrWinHwnd = hwnd
		qrWinMu.Unlock()
		procSetForegroundWindow.Call(hwnd)
		var msg winMsg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(r) <= 0 {
				o.OnExit()
				return
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}()
	return <-result
}

func createQRWindow(title string) (uintptr, error) {
	// Draw in real pixels on scaled (high DPI) screens.
	procSetProcessDPIAware.Call()

	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className := syscall.StringToUTF16Ptr("RemoteTouchpadQRWindow")
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	icon := uintptr(0)
	if exe, err := os.Executable(); err == nil {
		icon, _, _ = procExtractIconW.Call(hInstance,
			uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(exe))), 0)
		if icon <= 1 { // 0: no icon, 1: not an executable
			icon = 0
		}
	}
	if icon == 0 {
		icon, _, _ = procLoadIconW.Call(0, idiApplication)
	}
	wc := winWndClassEx{
		Style:         csHRedraw | csVRedraw,
		LpfnWndProc:   syscall.NewCallback(qrWndProc),
		HInstance:     hInstance,
		HIcon:         icon,
		HCursor:       cursor,
		LpszClassName: className,
		HIconSm:       icon,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return 0, err
	}

	screenW, _, _ := procGetSystemMetrics.Call(smCxScreen)
	screenH, _, _ := procGetSystemMetrics.Call(smCyScreen)
	h := int32(screenH) * 3 / 4
	w := h * 4 / 5
	x := (int32(screenW) - w) / 2
	y := (int32(screenH) - h) / 2
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(title))),
		wsOverlappedWindow|wsVisible,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		0, 0, hInstance, 0)
	if hwnd == 0 {
		if err == nil {
			err = errors.New("CreateWindowExW failed")
		}
		return 0, err
	}
	return hwnd, nil
}

func qrWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmEraseBkgnd:
		return 1 // everything is painted in wmPaint; avoids flicker
	case wmPaint:
		paintQRWindow(hwnd)
		return 0
	case wmClose:
		const mbYesNo, mbIconQuestion, mbDefButton2, idYes = 0x4, 0x20, 0x100, 6
		r, _, _ := procQRMessageBoxW.Call(hwnd,
			uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(qrWinCloseQuestion))),
			uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(qrWinOpts.Title))),
			mbYesNo|mbIconQuestion|mbDefButton2)
		if r == idYes {
			procDestroyWindow.Call(hwnd)
		}
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	case wmLButtonUp:
		x, y := int32(int16(lParam&0xFFFF)), int32(int16(lParam>>16&0xFFFF))
		if i := qrWinToggleHit(x, y); i >= 0 {
			flipToggle(hwnd, qrWinOpts.Toggles[i])
			return 0
		}
		if click := qrWinStatusHit(x, y); click != nil {
			click()
			return 0
		}
	case wmSetCursor:
		if lParam&0xFFFF == htClient {
			var pt winPoint
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			if qrWinToggleHit(pt.X, pt.Y) >= 0 || qrWinStatusHit(pt.X, pt.Y) != nil {
				cursor, _, _ := procLoadCursorW.Call(0, idcHand)
				procSetCursor.Call(cursor)
				return 1
			}
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

// qrWinToggleHit returns the index of the check box at (x, y), or -1.
func qrWinToggleHit(x, y int32) int {
	for i, r := range qrWinToggleRects {
		if inRect(x, y, r) {
			return i
		}
	}
	return -1
}

func flipToggle(hwnd uintptr, t Toggle) {
	if err := t.Set(!t.Get()); err != nil {
		const mbIconError = 0x10
		procQRMessageBoxW.Call(hwnd,
			uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("设置“"+t.Label+"”失败：\r\n"+err.Error()))),
			uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(qrWinOpts.Title))),
			mbIconError)
	}
	procInvalidateRect.Call(hwnd, 0, 0)
}

func textWidth(hdc uintptr, text string, font uintptr) int32 {
	old, _, _ := procSelectObject.Call(hdc, font)
	defer procSelectObject.Call(hdc, old)
	u := syscall.StringToUTF16(text)
	var size struct{ CX, CY int32 }
	procGetTextExtent.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1),
		uintptr(unsafe.Pointer(&size)))
	return size.CX
}

func fillRect(hdc uintptr, r winRect, brush uintptr) {
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), brush)
}

func createFont(height int32, weight int) uintptr {
	f, _, _ := procCreateFontW.Call(
		uintptr(-height), 0, 0, 0, uintptr(weight), 0, 0, 0,
		defaultCharset, 0, 0, cleartypeQuality, 0,
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("Microsoft YaHei"))))
	return f
}

func drawText(hdc uintptr, text string, r winRect, font uintptr, color uint32) {
	drawTextFlags(hdc, text, r, font, color, dtCenter)
}

func drawTextFlags(hdc uintptr, text string, r winRect, font uintptr, color uint32, align uintptr) {
	old, _, _ := procSelectObject.Call(hdc, font)
	procSetTextColor.Call(hdc, uintptr(color))
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(text))),
		^uintptr(0), // -1: null terminated
		uintptr(unsafe.Pointer(&r)),
		align|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
	procSelectObject.Call(hdc, old)
}

func paintQRWindow(hwnd uintptr) {
	var ps winPaintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	var client winRect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client)))
	white, _, _ := procGetStockObject.Call(whiteBrush)
	black, _, _ := procGetStockObject.Call(blackBrush)
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&client)), white)

	qrWinMu.Lock()
	defer qrWinMu.Unlock()
	w, h := client.Right, client.Bottom
	if w <= 0 || h <= 0 || len(qrWinBits) == 0 {
		return
	}
	address := qrWinOpts.Address
	code := qrWinOpts.Code
	if len(code) == 8 {
		code = code[:4] + " " + code[4:]
	}
	pad := max(h/50, 4)
	bigFit := func(text string) int32 { // large, but fits the width
		return max(min(h/12, w*3/(2*(int32(len(text))+2))), 16)
	}
	titleH := max(h/30, 13)
	addrH := bigFit(address)
	labelH := max(h/34, 12)
	codeH := bigFit(code)
	subH := max(h/42, 11)
	toggleH := max(h/38, 12)
	statusH := max(h/44, 11)
	hintH := max(h/48, 11)

	procSetBkMode.Call(hdc, bkTransparent)
	titleFont := createFont(titleH, fwNormal)
	addrFont := createFont(addrH, fwBold)
	labelFont := createFont(labelH, fwNormal)
	codeFont := createFont(codeH, fwBold)
	subFont := createFont(subH, fwNormal)
	statusFont := createFont(statusH, fwNormal)
	toggleFont := createFont(toggleH, fwNormal)
	hintFont := createFont(hintH, fwNormal)
	for _, f := range []uintptr{titleFont, addrFont, labelFont, codeFont, subFont, statusFont, toggleFont, hintFont} {
		defer procDeleteObject.Call(f)
	}

	y := pad
	line := func(text string, height int32, font uintptr, color uint32) {
		drawText(hdc, text, winRect{pad, y, w - pad, y + height*3/2}, font, color)
		y += height * 3 / 2
	}
	line(qrWinTitle, titleH, titleFont, 0x555555)
	line(address, addrH, addrFont, 0x000000)
	line(qrWinLabel, labelH, labelFont, 0x555555)
	line(code, codeH, codeFont, 0x8B3A1E) // COLORREF is BGR: dark blue
	line(qrWinSub, subH, subFont, 0x555555)
	if qrWinOpts.Note != "" {
		line(qrWinOpts.Note, subH, subFont, 0x2E7DB5) // BGR: amber-brown
	}

	bottom := h - pad - hintH*3/2
	if len(qrWinOpts.Toggles) > 0 {
		bottom -= toggleH * 3 / 2
	}
	if qrWinStatus != "" {
		bottom -= statusH * 3 / 2
	}
	n := int32(len(qrWinBits))
	module, x0, y0 := qrLayout(w, bottom-y, n)
	y0 += y
	for _, run := range qrWinRuns {
		fillRect(hdc, winRect{
			Left:   x0 + run.x*module,
			Top:    y0 + run.y*module,
			Right:  x0 + (run.x+run.length)*module,
			Bottom: y0 + (run.y+1)*module,
		}, black)
	}
	y = bottom

	qrWinStatusRect = winRect{}
	if qrWinStatus != "" {
		rowH := statusH * 3 / 2
		qrWinStatusRect = winRect{pad, y, w - pad, y + rowH}
		drawText(hdc, qrWinStatus, qrWinStatusRect, statusFont, 0xB05A00) // BGR: blue link
		y += rowH
	}

	// Check boxes side by side, centered; each box with its label is
	// clickable.
	qrWinToggleRects = qrWinToggleRects[:0]
	if len(qrWinOpts.Toggles) > 0 {
		box := toggleH
		gap := toggleH / 2
		spacing := toggleH * 2
		widths := make([]int32, len(qrWinOpts.Toggles))
		total := spacing * int32(len(widths)-1)
		for i, t := range qrWinOpts.Toggles {
			widths[i] = box + gap + textWidth(hdc, t.Label, toggleFont)
			total += widths[i]
		}
		left := (w - total) / 2
		rowH := toggleH * 3 / 2
		top := y + (rowH-box)/2
		border := max(box/10, 1)
		for i, t := range qrWinOpts.Toggles {
			fillRect(hdc, winRect{left, top, left + box, top + box}, black)
			fillRect(hdc, winRect{left + border, top + border, left + box - border, top + box - border}, white)
			if t.Get() {
				inset := box / 4
				fillRect(hdc, winRect{left + inset, top + inset, left + box - inset, top + box - inset}, black)
			}
			drawTextFlags(hdc, t.Label, winRect{left + box + gap, y, left + widths[i] + gap, y + rowH},
				toggleFont, 0x000000, dtLeft)
			qrWinToggleRects = append(qrWinToggleRects, winRect{left - gap/2, y, left + widths[i] + gap/2, y + rowH})
			left += widths[i] + spacing
		}
		y += rowH
	}
	line(qrWinHint, hintH, hintFont, 0x888888)
}
