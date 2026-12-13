//go:build !windows

/*
 *    This file is part of Remote-Touchpad.
 *
 *    Remote-Touchpad is free software: you can redistribute it and/or modify
 *    it under the terms of the GNU General Public License as published by
 *    the Free Software Foundation, either version 3 of the License, or
 *    (at your option) any later version.
 */

package terminal

// ShowQRWindow is only implemented on Windows; elsewhere the terminal
// QR code is used.
func ShowQRWindow(o QRWindowOptions) error {
	return nil
}

func UpdateQRWindow(code, url string) error {
	return nil
}

func ShowReceivedFile(text string, onClick func()) {}
