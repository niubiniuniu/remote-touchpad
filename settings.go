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

// Modified: settings changed in the window, kept between runs, in
// %AppData%\RemoteTouchpad (Windows) or ~/.config/RemoteTouchpad.
// The self-signed HTTPS certificate is stored there too.

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type settings struct {
	HTTPS bool `json:"https"`
}

func settingsDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "RemoteTouchpad"), nil
}

// loadSettings returns the saved settings, or the defaults (HTTP).
func loadSettings() settings {
	var s settings
	dir, err := settingsDir()
	if err != nil {
		return s
	}
	if data, err := os.ReadFile(filepath.Join(dir, "settings.json")); err == nil {
		json.Unmarshal(data, &s)
	}
	return s
}

func saveSettings(s settings) error {
	dir, err := settingsDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "settings.json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "settings.json"))
}

// filterArgs returns args without the flags in drop ("-name",
// "-name=value", and "-name value" for flags that take a value).
func filterArgs(args []string, drop ...string) []string {
	takesValue := map[string]bool{"autostart": true}
	var kept []string
	for i := 0; i < len(args); i++ {
		name, _, hasValue := cutFlag(args[i])
		skip := false
		for _, d := range drop {
			if name == trimDashes(d) {
				skip = true
			}
		}
		if skip {
			if takesValue[name] && !hasValue {
				i++ // its value
			}
			continue
		}
		kept = append(kept, args[i])
	}
	return kept
}

func trimDashes(s string) string {
	for len(s) > 0 && s[0] == '-' {
		s = s[1:]
	}
	return s
}

func cutFlag(arg string) (name, value string, hasValue bool) {
	name = trimDashes(arg)
	for i := 0; i < len(name); i++ {
		if name[i] == '=' {
			return name[:i], name[i+1:], true
		}
	}
	return name, "", false
}
