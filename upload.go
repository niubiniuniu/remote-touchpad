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

// Modified: approved phones can send files into this computer's
// Downloads folder.
//
// PUT /upload, body = file content, headers:
//   X-Token:     token from the approval handshake
//   X-File-Name: file name, percent-encoded (encodeURIComponent)
// Answer: JSON {"name": saved file name} or {"error": message}.

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxFileNameBytes = 200

type receivedFile struct {
	Path string // where it was saved
	From string // label of the phone
	Size int64
}

type uploadHandler struct {
	auth       *authManager
	dir        func() (string, error) // where files go
	maxSize    int64                  // bytes per file
	onReceived func(receivedFile)
}

func writeUploadJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func uploadError(w http.ResponseWriter, status int, message string) {
	writeUploadJSON(w, status, map[string]string{"error": message})
}

func (h *uploadHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", http.MethodPut)
		uploadError(w, http.StatusMethodNotAllowed, "只支持 PUT")
		return
	}
	// A custom header can't be sent cross-site without a CORS preflight,
	// which this server never allows; so this also stops other web pages.
	from, ok := h.auth.tokenLabel(r.Header.Get("X-Token"))
	if !ok {
		uploadError(w, http.StatusForbidden, "没有授权，请重新连接")
		return
	}
	name, err := url.PathUnescape(r.Header.Get("X-File-Name"))
	if err != nil {
		uploadError(w, http.StatusBadRequest, "文件名无效")
		return
	}
	name = sanitizeFileName(name)
	if r.ContentLength > h.maxSize {
		uploadError(w, http.StatusRequestEntityTooLarge, tooLargeMessage(h.maxSize))
		return
	}
	dir, err := h.dir()
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		log.Printf("文件接收失败：找不到下载文件夹：%v", err)
		uploadError(w, http.StatusInternalServerError, "电脑上找不到下载文件夹")
		return
	}
	f, path, err := createUnique(dir, name)
	if err != nil {
		log.Printf("文件接收失败：%v", err)
		uploadError(w, http.StatusInternalServerError, "电脑上无法创建文件")
		return
	}
	size, err := io.Copy(f, http.MaxBytesReader(w, r.Body, h.maxSize))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path) // no half files
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			uploadError(w, http.StatusRequestEntityTooLarge, tooLargeMessage(h.maxSize))
			return
		}
		log.Printf("文件接收中断：%s：%v", filepath.Base(path), err)
		uploadError(w, http.StatusBadRequest, "传输中断")
		return
	}
	markFromInternet(path)
	log.Printf("收到文件：%s（%s，来自 %s）", path, formatSize(size), from)
	if h.onReceived != nil {
		h.onReceived(receivedFile{Path: path, From: from, Size: size})
	}
	writeUploadJSON(w, http.StatusOK, map[string]any{"name": filepath.Base(path), "size": size})
}

func tooLargeMessage(max int64) string {
	return "文件太大，最大 " + formatSize(max)
}

func formatSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// sanitizeFileName makes name safe as a single file name on Windows,
// macOS and Linux: no directories, no reserved characters or names, not
// too long.
func sanitizeFileName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	name = strings.TrimLeft(name, " ")
	if name == "" || strings.Trim(name, ".") == "" {
		name = "文件"
	}
	stem, _, _ := strings.Cut(name, ".")
	if windowsReservedNames[strings.ToUpper(strings.TrimSpace(stem))] {
		name = "_" + name
	}
	if len(name) > maxFileNameBytes {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		stem := name[:len(name)-len(ext)]
		limit := maxFileNameBytes - len(ext)
		for limit > 0 && !utf8.RuneStart(stem[limit]) {
			limit--
		}
		name = strings.TrimRight(stem[:limit], ". ") + ext
	}
	return name
}

// createUnique creates dir/name, or "name (1).ext", "name (2).ext", ...
// if it exists. Never overwrites.
func createUnique(dir, name string) (*os.File, string, error) {
	ext := filepath.Ext(name)
	stem := name[:len(name)-len(ext)]
	for i := 0; i < 10000; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		path := filepath.Join(dir, candidate)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			return f, path, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", errors.New("too many files with the same name")
}
