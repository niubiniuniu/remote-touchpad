//go:build !windows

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
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
)

// terminalApprover asks in the terminal, one request at a time.
type terminalApprover struct {
	turn      chan struct{} // holds one token: whose turn it is to ask
	lines     chan string
	startOnce sync.Once
}

func newPlatformApprover() approver {
	a := &terminalApprover{turn: make(chan struct{}, 1), lines: make(chan string)}
	a.turn <- struct{}{}
	return a
}

func (a *terminalApprover) readLines() {
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		a.lines <- scanner.Text()
	}
	fmt.Println("无法从终端读取输入，所有申请都会被拒绝（可用 -approval=false 关闭授权）")
	close(a.lines)
}

func (a *terminalApprover) Approve(ctx context.Context, req approvalRequest) bool {
	select {
	case <-a.turn:
		defer func() { a.turn <- struct{}{} }()
	case <-ctx.Done():
		return false
	}
	a.startOnce.Do(func() { go a.readLines() })
	fmt.Printf("\n有手机申请控制这台电脑：%s\n核对码 %s（请和手机上显示的核对）。允许吗？[y/N] ",
		req.label(), req.Code)
	for {
		select {
		case line, ok := <-a.lines:
			if !ok {
				return false
			}
			answer := strings.ToLower(strings.TrimSpace(line))
			return answer == "y" || answer == "yes" || answer == "是"
		case <-ctx.Done():
			fmt.Printf("\n（申请 #%d 已结束）\n", req.ID)
			return false
		}
	}
}
