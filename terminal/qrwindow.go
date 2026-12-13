/*
 *    Copyright (c) 2018 Unrud <unrud@outlook.com>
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

// Modified: graphical QR code window (font independent rendering).

package terminal

import qrcode "github.com/skip2/go-qrcode"

// QRWindowOptions configures the address window.
type QRWindowOptions struct {
	Title   string // window caption
	Address string // what to type on the phone, e.g. "192.168.1.5:57538"
	Code    string // access code, shown formatted ("1234 5678")
	URL     string // encoded in the QR code
	OnExit  func() // called after the user confirmed closing the window
	Note    string // extra line under the instructions, e.g. about HTTPS
	// Check boxes at the bottom, e.g. "开机自动启动", "HTTPS 加密".
	Toggles []Toggle
}

// Toggle is a clickable check box in the address window.
type Toggle struct {
	Label string
	Get   func() bool
	Set   func(bool) error // an error is shown in a message box
}

// qrQuietZone is the white border around the code, in modules.
const qrQuietZone = 2

// qrRun is a horizontal run of dark modules.
type qrRun struct {
	x, y, length int32
}

// generateQRBits returns the QR code matrix without its built-in border.
func generateQRBits(message string) ([][]bool, error) {
	q, err := qrcode.New(message, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	q.DisableBorder = true
	return q.Bitmap(), nil
}

// qrRuns merges adjacent dark modules of each row, so a row is drawn
// with few rectangles.
func qrRuns(bits [][]bool) []qrRun {
	var runs []qrRun
	for y, row := range bits {
		for x := 0; x < len(row); {
			if !row[x] {
				x++
				continue
			}
			start := x
			for x < len(row) && row[x] {
				x++
			}
			runs = append(runs, qrRun{int32(start), int32(y), int32(x - start)})
		}
	}
	return runs
}

// qrLayout fits a code of n modules (plus quiet zone) into the area
// w x h. It returns the integer module size in pixels and the top-left
// corner of the first module, centered in the area. Integer sizes keep
// every module edge sharp, which matters for scanning.
func qrLayout(w, h, n int32) (module, x0, y0 int32) {
	total := n + 2*qrQuietZone
	side := min(w, h)
	module = max(side/total, 1)
	x0 = (w - module*n) / 2
	y0 = (h - module*n) / 2
	return
}
