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

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// downloadsDir is XDG_DOWNLOAD_DIR from user-dirs.dirs on Linux, else
// ~/Downloads (also on macOS).
func downloadsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	if f, err := os.Open(filepath.Join(config, "user-dirs.dirs")); err == nil {
		defer f.Close()
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			value, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "XDG_DOWNLOAD_DIR=")
			if !ok {
				continue
			}
			value = strings.Trim(value, `"`)
			value = strings.Replace(value, "$HOME", home, 1)
			if filepath.IsAbs(value) && value != home {
				return value, nil
			}
		}
	}
	return filepath.Join(home, "Downloads"), nil
}

func markFromInternet(string) {}

func openInFolder(string) {}
