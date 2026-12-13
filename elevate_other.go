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

const elevatedRelaunchFlag = "-elevated-relaunch"

var (
	errNotElevated = errors.New("not elevated")
	errRelaunched  = errors.New("restarted as administrator")
)

// ensureElevated: only Windows restarts itself as administrator.
func ensureElevated() error { return nil }
