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

// Modified: replaces the shared-secret login with a request that the
// user of this computer approves.

package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/net/websocket"
)

const (
	approvalTimeout     = 60 * time.Second // unanswered requests are denied
	deniedCooldown      = 30 * time.Second // per IP, after a denial
	helloTimeout        = 15 * time.Second
	maxPendingRequests  = 3 // at the same time, all IPs
	maxDeviceNameLength = 20

	// The access code shown on this computer's screen logs in without
	// asking, once: then a new code is made. Guessing is limited per IP
	// and for all IPs together; with 10^8 codes that makes guessing
	// hopeless.
	accessCodeLength   = 8
	maxCodeFailsPerIP  = 5
	codeLockout        = time.Minute
	maxCodeFailsGlobal = 30
	codeFailWindow     = 10 * time.Minute
)

// Messages from server to phone. The first message from the phone is
// a clientHello.
const (
	msgPending  = "pending"  // waiting for the computer, shows code
	msgApproved = "approved" // carries token and config
	msgDenied   = "denied"
	msgTimeout  = "timeout"
	msgBusy     = "busy"     // too many requests waiting
	msgCooldown = "cooldown" // denied recently, try again later
	msgBadCode  = "badcode"  // wrong access code, Left tries before lockout
	msgLocked   = "locked"   // too many wrong codes, try again in Wait s
	msgExpired  = "expired"  // Resume with an unknown token

	// After approval: the computer refused the last input (UAC prompt,
	// lock screen). The connection stays.
	msgBlocked = "blocked"
)

type clientHello struct {
	Token string `json:"token"`
	Name  string `json:"name"`
	Code  string `json:"code"` // access code; empty to ask for approval
	// Resume: only reconnect with Token; if it's unknown, answer
	// msgExpired instead of asking (phones reconnecting by themselves
	// must not pop up dialogs).
	Resume bool `json:"resume"`
}

type serverMessage struct {
	Type   string  `json:"type"`
	Code   string  `json:"code,omitempty"`
	Token  string  `json:"token,omitempty"`
	Wait   int     `json:"wait,omitempty"` // seconds, for msgCooldown/msgLocked
	Left   int     `json:"left,omitempty"` // tries left, for msgBadCode
	Config *config `json:"config,omitempty"`
}

// approvalRequest is what the user of this computer sees.
type approvalRequest struct {
	ID     int
	Code   string // check code, also shown on the phone, so the right one is approved
	IP     string
	Name   string // typed on the phone, may be empty
	Device string // from the User-Agent, e.g. "Android · 微信"
}

func (r approvalRequest) label() string {
	s := r.IP
	if r.Name != "" {
		s = r.Name + " " + s
	}
	return s + " (" + r.Device + ")"
}

// approver asks the user of this computer. Approve blocks until the
// user decides or ctx ends; when ctx ends it must give up promptly
// (closing any dialog) and return false.
type approver interface {
	Approve(ctx context.Context, req approvalRequest) bool
}

// autoApprover is used with -approval=false.
type autoApprover struct{}

func (autoApprover) Approve(context.Context, approvalRequest) bool { return true }

type codeFails struct {
	count       int
	lockedUntil time.Time
}

type authManager struct {
	approver   approver
	config     config
	accessCode string
	// onCodeChange is called (without the lock held) with each new
	// access code, to show it on the screen.
	onCodeChange func(code string)
	timeout      time.Duration
	cooldown     time.Duration

	mu          sync.Mutex
	tokens      map[string]string // token -> label of the approved device
	pendingByIP map[string]bool
	pending     int
	deniedUntil map[string]time.Time
	nextID      int
	codeFails   map[string]*codeFails
	globalFails []time.Time // recent wrong codes from all IPs
}

func newAuthManager(a approver, c config, onCodeChange func(string)) *authManager {
	return &authManager{
		approver:     a,
		config:       c,
		accessCode:   randomAccessCode(),
		onCodeChange: onCodeChange,
		codeFails:    make(map[string]*codeFails),
		timeout:      approvalTimeout,
		cooldown:     deniedCooldown,
		tokens:       make(map[string]string),
		pendingByIP:  make(map[string]bool),
		deniedUntil:  make(map[string]time.Time),
	}
}

func randomCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		log.Fatal(err)
	}
	return fmt.Sprintf("%04d", n.Int64())
}

// RandomAccessCode returns accessCodeLength random digits.
func randomAccessCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		log.Fatal(err)
	}
	return fmt.Sprintf("%08d", n.Int64())
}

// FormatAccessCode groups the digits for reading, e.g. "1234 5678".
func formatAccessCode(code string) string {
	if len(code) != accessCodeLength {
		return code
	}
	return code[:4] + " " + code[4:]
}

func randomToken() string {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		log.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// tokenLabel returns the label of the phone that token was given to.
func (m *authManager) tokenLabel(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	label, ok := m.tokens[token]
	return label, ok
}

func (m *authManager) checkToken(token string) bool {
	if token == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.tokens[token]
	return ok
}

// reserve claims a pending slot for ip, or says why it can't.
func (m *authManager) reserve(ip string) (id int, refusal *serverMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if until, ok := m.deniedUntil[ip]; ok {
		if wait := time.Until(until); wait > 0 {
			return 0, &serverMessage{Type: msgCooldown, Wait: int(wait.Seconds()) + 1}
		}
		delete(m.deniedUntil, ip)
	}
	if m.pendingByIP[ip] || m.pending >= maxPendingRequests {
		return 0, &serverMessage{Type: msgBusy}
	}
	m.pendingByIP[ip] = true
	m.pending++
	m.nextID++
	return m.nextID, nil
}

func (m *authManager) release(ip string, denied bool, label string) (token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.pendingByIP, ip)
	m.pending--
	if denied {
		m.deniedUntil[ip] = time.Now().Add(m.cooldown)
	}
	if label != "" {
		token = randomToken()
		m.tokens[token] = label
	}
	return token
}

// AccessCode returns the current access code.
func (m *authManager) AccessCode() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.accessCode
}

// checkAccessCode compares code with the access code, counting wrong
// guesses. On success it returns a new token and replaces the access
// code, which then is newCode.
func (m *authManager) checkAccessCode(ip, code, label string) (token, newCode string, refusal *serverMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	f := m.codeFails[ip]
	if f == nil {
		f = &codeFails{}
		m.codeFails[ip] = f
	}
	if wait := f.lockedUntil.Sub(now); wait > 0 {
		return "", "", &serverMessage{Type: msgLocked, Wait: int(wait.Seconds()) + 1}
	}
	recent := m.globalFails[:0]
	for _, t := range m.globalFails {
		if now.Sub(t) < codeFailWindow {
			recent = append(recent, t)
		}
	}
	m.globalFails = recent
	if len(m.globalFails) >= maxCodeFailsGlobal {
		wait := m.globalFails[0].Add(codeFailWindow).Sub(now)
		return "", "", &serverMessage{Type: msgLocked, Wait: int(wait.Seconds()) + 1}
	}
	digits := strings.TrimSpace(strings.ReplaceAll(code, " ", ""))
	if subtle.ConstantTimeCompare([]byte(digits), []byte(m.accessCode)) == 1 {
		delete(m.codeFails, ip)
		token = randomToken()
		m.tokens[token] = label
		for newCode = randomAccessCode(); newCode == m.accessCode; newCode = randomAccessCode() {
		}
		m.accessCode = newCode
		return token, newCode, nil
	}
	f.count++
	m.globalFails = append(m.globalFails, now)
	if f.count >= maxCodeFailsPerIP {
		f.count = 0
		f.lockedUntil = now.Add(codeLockout)
		return "", "", &serverMessage{Type: msgLocked, Wait: int(codeLockout.Seconds())}
	}
	return "", "", &serverMessage{Type: msgBadCode, Left: maxCodeFailsPerIP - f.count}
}

// handshake runs before any command is accepted. It returns true when
// the phone may control this computer.
func (m *authManager) handshake(ws *websocket.Conn) bool {
	ws.SetReadDeadline(time.Now().Add(helloTimeout))
	var hello clientHello
	if err := websocket.JSON.Receive(ws, &hello); err != nil {
		return false
	}
	ws.SetReadDeadline(time.Time{})

	if m.checkToken(hello.Token) {
		cfg := m.config
		return websocket.JSON.Send(ws, serverMessage{
			Type: msgApproved, Token: hello.Token, Config: &cfg}) == nil
	}

	if hello.Resume {
		websocket.JSON.Send(ws, serverMessage{Type: msgExpired})
		return false
	}

	req := request(ws, hello)
	if hello.Code != "" {
		token, newCode, refusal := m.checkAccessCode(req.IP, hello.Code, req.label())
		if refusal != nil {
			log.Printf("验证码错误：%s", req.label())
			websocket.JSON.Send(ws, refusal)
			return false
		}
		log.Printf("验证码登录：%s，验证码已更换为 %s", req.label(), formatAccessCode(newCode))
		if m.onCodeChange != nil {
			m.onCodeChange(newCode)
		}
		cfg := m.config
		return websocket.JSON.Send(ws, serverMessage{
			Type: msgApproved, Token: token, Config: &cfg}) == nil
	}

	id, refusal := m.reserve(req.IP)
	if refusal != nil {
		websocket.JSON.Send(ws, refusal)
		return false
	}
	req.ID = id
	req.Code = randomCode()
	if err := websocket.JSON.Send(ws, serverMessage{Type: msgPending, Code: req.Code}); err != nil {
		m.release(req.IP, false, "")
		return false
	}
	log.Printf("授权申请 #%d：%s，核对码 %s", req.ID, req.label(), req.Code)

	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()
	// The phone sends nothing while it waits, so any read result means
	// it left (or broke the protocol): stop asking.
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		var ignored string
		websocket.Message.Receive(ws, &ignored)
		cancel()
	}()

	approved := m.approver.Approve(ctx, req)
	ctxErr := ctx.Err()
	if approved && ctxErr != nil {
		approved = false // decided too late
	}
	// Stop the reader before the command loop reads from ws again.
	ws.SetReadDeadline(time.Now())
	<-readerDone
	ws.SetReadDeadline(time.Time{})
	left := ctxErr != nil && errors.Is(ctxErr, context.Canceled)

	switch {
	case approved:
		token := m.release(req.IP, false, req.label())
		log.Printf("授权申请 #%d：已允许", req.ID)
		cfg := m.config
		return websocket.JSON.Send(ws, serverMessage{
			Type: msgApproved, Token: token, Config: &cfg}) == nil
	case left:
		m.release(req.IP, false, "")
		log.Printf("授权申请 #%d：手机已离开", req.ID)
	case ctxErr != nil:
		m.release(req.IP, false, "")
		log.Printf("授权申请 #%d：超时未处理，已拒绝", req.ID)
		websocket.JSON.Send(ws, serverMessage{Type: msgTimeout})
	default:
		m.release(req.IP, true, "")
		log.Printf("授权申请 #%d：已拒绝", req.ID)
		websocket.JSON.Send(ws, serverMessage{Type: msgDenied})
	}
	return false
}

func request(ws *websocket.Conn, hello clientHello) approvalRequest {
	r := ws.Request()
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	return approvalRequest{
		IP:     ip,
		Name:   cleanName(hello.Name),
		Device: describeDevice(r.UserAgent()),
	}
}

// cleanName keeps the typed name short and printable, since it is shown
// in a dialog on this computer.
func cleanName(name string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(name) {
		if n >= maxDeviceNameLength {
			break
		}
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			n++
		}
	}
	return strings.TrimSpace(b.String())
}

var androidModelRe = regexp.MustCompile(`Android [\d.]+; ([^;)]+?)(?: Build/|\))`)

// describeDevice turns a User-Agent into e.g. "Android V2219A · 微信".
func describeDevice(ua string) string {
	system := "未知设备"
	switch {
	case strings.Contains(ua, "HarmonyOS") || strings.Contains(ua, "OpenHarmony"):
		system = "鸿蒙"
	case strings.Contains(ua, "iPhone"):
		system = "iPhone"
	case strings.Contains(ua, "iPad"):
		system = "iPad"
	case strings.Contains(ua, "Android"):
		system = "Android"
		if m := androidModelRe.FindStringSubmatch(ua); m != nil && m[1] != "K" {
			system += " " + m[1]
		}
	case strings.Contains(ua, "Windows"):
		system = "Windows"
	case strings.Contains(ua, "Macintosh"):
		system = "Mac"
	case strings.Contains(ua, "Linux"):
		system = "Linux"
	}
	browser := ""
	switch {
	case strings.Contains(ua, "MicroMessenger"):
		browser = "微信"
	case strings.Contains(ua, "DingTalk"):
		browser = "钉钉"
	case strings.Contains(ua, "MQQBrowser") || strings.Contains(ua, " QQ/"):
		browser = "QQ"
	case strings.Contains(ua, "UCBrowser"):
		browser = "UC"
	case strings.Contains(ua, "Quark"):
		browser = "夸克"
	case strings.Contains(ua, "EdgA/") || strings.Contains(ua, "EdgiOS/") || strings.Contains(ua, "Edg/"):
		browser = "Edge"
	case strings.Contains(ua, "Firefox/") || strings.Contains(ua, "FxiOS/"):
		browser = "Firefox"
	case strings.Contains(ua, "CriOS/") || strings.Contains(ua, "Chrome/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	}
	if browser == "" {
		return system
	}
	return system + " · " + browser
}
