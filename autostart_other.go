//go:build !windows

/*
 *    This file is part of Remote-Touchpad.
 *
 *    Remote-Touchpad is free software: you can redistribute it and/or modify
 *    it under the terms of the GNU General Public License as published by
 *    the Free Software Foundation, either version 3 of the License, or
 *    (at your option) any later version.
 */

package main

import "errors"

const waitNetworkFlag = "-wait-network"

func autostartSupported() bool { return false }

func autostartEnabled() bool { return false }

func setAutostart(bool) error {
	return errors.New("开机自动启动只支持 Windows")
}
