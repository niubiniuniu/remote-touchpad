package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// fakeApprover answers with decide, or waits for ctx when decide is nil.
type fakeApprover struct {
	decide   func(approvalRequest) bool
	calls    atomic.Int32
	canceled atomic.Int32
	asked    chan approvalRequest
}

func (f *fakeApprover) Approve(ctx context.Context, req approvalRequest) bool {
	f.calls.Add(1)
	if f.asked != nil {
		f.asked <- req
	}
	if f.decide != nil {
		return f.decide(req)
	}
	<-ctx.Done()
	f.canceled.Add(1)
	return false
}

type testServer struct {
	auth     *authManager
	ws       string // websocket URL
	http     string // base URL
	commands chan string
	codes    chan string // new access codes
	dir      string      // download folder
	received chan receivedFile
}

func startServer(t *testing.T, a approver) (*authManager, string, chan string) {
	s := startTestServer(t, a)
	return s.auth, s.ws, s.commands
}

func startTestServer(t *testing.T, a approver) *testServer {
	s := &testServer{
		commands: make(chan string, 10),
		codes:    make(chan string, 10),
		dir:      t.TempDir(),
		received: make(chan receivedFile, 10),
	}
	s.auth = newAuthManager(a, config{UpdateRate: 30}, func(code string) { s.codes <- code })
	mux := http.NewServeMux()
	mux.Handle("/upload", &uploadHandler{
		auth:       s.auth,
		dir:        func() (string, error) { return s.dir, nil },
		maxSize:    1000,
		onReceived: func(f receivedFile) { s.received <- f },
	})
	mux.Handle("/ws", websocket.Handler(func(ws *websocket.Conn) {
		if !s.auth.handshake(ws) {
			return
		}
		var m string
		for websocket.Message.Receive(ws, &m) == nil {
			s.commands <- m
		}
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s.http = srv.URL
	s.ws = "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	return s
}

func dial(t *testing.T, url string, hello clientHello) *websocket.Conn {
	cfg, _ := websocket.NewConfig(url, "http://localhost/")
	cfg.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 13; V2219A Build/TP1A) AppleWebKit/537.36 Chrome/120 Mobile Safari/537.36 MicroMessenger/8.0")
	ws, err := websocket.DialConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	if err := websocket.JSON.Send(ws, hello); err != nil {
		t.Fatal(err)
	}
	return ws
}

func recv(t *testing.T, ws *websocket.Conn) serverMessage {
	t.Helper()
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	var m serverMessage
	if err := websocket.JSON.Receive(ws, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestApproveThenTokenReuse(t *testing.T) {
	fa := &fakeApprover{decide: func(r approvalRequest) bool {
		if r.ID == 1 && r.Name != "张三" || r.Device != "Android V2219A · 微信" || len(r.Code) != 4 {
			t.Errorf("unexpected request %+v", r)
		}
		return true
	}}
	_, url, commands := startServer(t, fa)
	ws := dial(t, url, clientHello{Name: " 张三\x07 "})
	pending := recv(t, ws)
	if pending.Type != msgPending || len(pending.Code) != 4 {
		t.Fatalf("got %+v", pending)
	}
	ok := recv(t, ws)
	if ok.Type != msgApproved || ok.Token == "" || ok.Config == nil || ok.Config.UpdateRate != 30 {
		t.Fatalf("got %+v", ok)
	}
	// Commands reach the command loop after the handshake.
	websocket.Message.Send(ws, "m1;2")
	select {
	case c := <-commands:
		if c != "m1;2" {
			t.Fatalf("command %q", c)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("command not received")
	}
	// Reconnect with the token: no new question.
	ws2 := dial(t, url, clientHello{Token: ok.Token})
	if m := recv(t, ws2); m.Type != msgApproved || m.Token != ok.Token {
		t.Fatalf("got %+v", m)
	}
	if fa.calls.Load() != 1 {
		t.Fatalf("approver asked %d times", fa.calls.Load())
	}
	// A wrong token means asking again.
	ws3 := dial(t, url, clientHello{Token: "bogus"})
	if m := recv(t, ws3); m.Type != msgPending {
		t.Fatalf("got %+v", m)
	}
}

func TestDenyThenCooldown(t *testing.T) {
	fa := &fakeApprover{decide: func(approvalRequest) bool { return false }}
	_, url, _ := startServer(t, fa)
	ws := dial(t, url, clientHello{})
	recv(t, ws)
	if m := recv(t, ws); m.Type != msgDenied {
		t.Fatalf("got %+v", m)
	}
	ws2 := dial(t, url, clientHello{})
	if m := recv(t, ws2); m.Type != msgCooldown || m.Wait < 25 || m.Wait > 31 {
		t.Fatalf("got %+v", m)
	}
}

func TestTimeout(t *testing.T) {
	fa := &fakeApprover{}
	auth, url, _ := startServer(t, fa)
	auth.timeout = 300 * time.Millisecond
	ws := dial(t, url, clientHello{})
	recv(t, ws)
	if m := recv(t, ws); m.Type != msgTimeout {
		t.Fatalf("got %+v", m)
	}
	// A timeout is no denial: asking again is allowed right away.
	ws2 := dial(t, url, clientHello{})
	if m := recv(t, ws2); m.Type != msgPending {
		t.Fatalf("got %+v", m)
	}
}

func TestPhoneLeavesWhilePending(t *testing.T) {
	fa := &fakeApprover{asked: make(chan approvalRequest, 1)}
	auth, url, _ := startServer(t, fa)
	ws := dial(t, url, clientHello{})
	recv(t, ws)
	<-fa.asked
	ws.Close()
	deadline := time.Now().Add(3 * time.Second)
	for fa.canceled.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if fa.canceled.Load() != 1 {
		t.Fatal("dialog was not closed when the phone left")
	}
	time.Sleep(50 * time.Millisecond)
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if auth.pending != 0 || len(auth.pendingByIP) != 0 || len(auth.deniedUntil) != 0 {
		t.Fatalf("state not released: %d %v %v", auth.pending, auth.pendingByIP, auth.deniedUntil)
	}
}

func TestOnePendingPerIP(t *testing.T) {
	fa := &fakeApprover{asked: make(chan approvalRequest, 5)}
	_, url, _ := startServer(t, fa)
	ws := dial(t, url, clientHello{})
	recv(t, ws)
	ws2 := dial(t, url, clientHello{}) // same IP (127.0.0.1)
	if m := recv(t, ws2); m.Type != msgBusy {
		t.Fatalf("got %+v", m)
	}
}

func TestMaxPending(t *testing.T) {
	auth := newAuthManager(&fakeApprover{}, config{}, nil)
	for i, ip := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"} {
		if _, r := auth.reserve(ip); r != nil {
			t.Fatalf("%d refused: %+v", i, r)
		}
	}
	if _, r := auth.reserve("10.0.0.4"); r == nil || r.Type != msgBusy {
		t.Fatalf("got %+v", r)
	}
	auth.release("10.0.0.1", false, "")
	if _, r := auth.reserve("10.0.0.4"); r != nil {
		t.Fatalf("got %+v", r)
	}
}

func TestDescribeDevice(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Mobile/15E148 Safari/604.1": "iPhone · Safari",
		"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 Chrome/120.0 Mobile Safari/537.36":                             "Android · Chrome",
		"Mozilla/5.0 (Linux; Android 12; HarmonyOS; NOH-AN00) AppleWebKit/537.36 Chrome/99 Mobile Safari/537.36 EdgA/120":     "鸿蒙 · Edge",
		"": "未知设备",
	} {
		if got := describeDevice(ua); got != want {
			t.Errorf("%q: got %q, want %q", ua, got, want)
		}
	}
}

func TestAccessCodeOneTime(t *testing.T) {
	fa := &fakeApprover{decide: func(approvalRequest) bool { return true }}
	s := startTestServer(t, fa)
	code := s.auth.AccessCode()
	if len(code) != 8 {
		t.Fatalf("code %q", code)
	}
	ws := dial(t, s.ws, clientHello{Code: code[:4] + " " + code[4:]})
	m := recv(t, ws)
	if m.Type != msgApproved || m.Token == "" {
		t.Fatalf("got %+v", m)
	}
	if fa.calls.Load() != 0 {
		t.Fatal("approver asked for a code login")
	}
	var newCode string
	select {
	case newCode = <-s.codes:
	case <-time.After(time.Second):
		t.Fatal("no new code announced")
	}
	if newCode == code || newCode != s.auth.AccessCode() {
		t.Fatalf("code not replaced: %q -> %q", code, newCode)
	}
	// The used code no longer works.
	ws2 := dial(t, s.ws, clientHello{Code: code})
	if m := recv(t, ws2); m.Type != msgBadCode || m.Left != maxCodeFailsPerIP-1 {
		t.Fatalf("got %+v", m)
	}
	// The token from the code login works.
	ws3 := dial(t, s.ws, clientHello{Token: m.Token})
	if m := recv(t, ws3); m.Type != msgApproved {
		t.Fatalf("got %+v", m)
	}
}

func TestAccessCodeLockout(t *testing.T) {
	s := startTestServer(t, &fakeApprover{})
	wrong := "00000000"
	if s.auth.AccessCode() == wrong {
		wrong = "11111111"
	}
	for i := 1; i <= maxCodeFailsPerIP; i++ {
		ws := dial(t, s.ws, clientHello{Code: wrong})
		m := recv(t, ws)
		if i < maxCodeFailsPerIP && (m.Type != msgBadCode || m.Left != maxCodeFailsPerIP-i) {
			t.Fatalf("try %d: got %+v", i, m)
		}
		if i == maxCodeFailsPerIP && (m.Type != msgLocked || m.Wait < 55) {
			t.Fatalf("try %d: got %+v", i, m)
		}
	}
	// Locked: even the right code is refused now.
	ws := dial(t, s.ws, clientHello{Code: s.auth.AccessCode()})
	if m := recv(t, ws); m.Type != msgLocked {
		t.Fatalf("got %+v", m)
	}
}

func TestAccessCodeGlobalLimit(t *testing.T) {
	auth := newAuthManager(&fakeApprover{}, config{}, nil)
	wrong := "00000000"
	if auth.AccessCode() == wrong {
		wrong = "11111111"
	}
	for i := 0; i < maxCodeFailsGlobal; i++ {
		ip := "10.0.0." + string(rune('a'+i)) // a different IP each time
		if _, _, r := auth.checkAccessCode(ip, wrong, ""); r == nil || r.Type != msgBadCode {
			t.Fatalf("%d: got %+v", i, r)
		}
	}
	if _, _, r := auth.checkAccessCode("10.9.9.9", auth.AccessCode(), ""); r == nil || r.Type != msgLocked {
		t.Fatalf("got %+v", r)
	}
}

func upload(t *testing.T, s *testServer, token, name, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, s.http+"/upload", strings.NewReader(body))
	req.Header.Set("X-Token", token)
	req.Header.Set("X-File-Name", url.PathEscape(name))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var answer map[string]any
	json.NewDecoder(resp.Body).Decode(&answer)
	return resp.StatusCode, answer
}

func TestUpload(t *testing.T) {
	s := startTestServer(t, &fakeApprover{})
	ws := dial(t, s.ws, clientHello{Code: s.auth.AccessCode(), Name: "张三"})
	token := recv(t, ws).Token

	if status, _ := upload(t, s, "bogus", "a.txt", "x"); status != http.StatusForbidden {
		t.Fatalf("no token: %d", status)
	}
	status, answer := upload(t, s, token, "照片 1.jpg", "hello")
	if status != 200 || answer["name"] != "照片 1.jpg" {
		t.Fatalf("%d %v", status, answer)
	}
	if b, _ := os.ReadFile(filepath.Join(s.dir, "照片 1.jpg")); string(b) != "hello" {
		t.Fatalf("content %q", b)
	}
	if f := <-s.received; !strings.Contains(f.From, "张三") || f.Size != 5 {
		t.Fatalf("received %+v", f)
	}
	// Same name again: not overwritten.
	_, answer = upload(t, s, token, "照片 1.jpg", "second")
	if answer["name"] != "照片 1 (1).jpg" {
		t.Fatalf("%v", answer)
	}
	// Path tricks stay inside the folder.
	_, answer = upload(t, s, token, `..\..\evil.bat`, "x")
	if answer["name"] != "evil.bat" {
		t.Fatalf("%v", answer)
	}
	// Too large: refused and no file left behind.
	status, _ = upload(t, s, token, "big.bin", strings.Repeat("x", 1001))
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("big: %d", status)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "big.bin")); !os.IsNotExist(err) {
		t.Fatalf("partial file left: %v", err)
	}
}

func TestSanitizeFileName(t *testing.T) {
	long := strings.Repeat("长", 100) + ".txt" // 304 bytes
	for in, want := range map[string]string{
		"a.txt":         "a.txt",
		"../../x.png":   "x.png",
		`C:\dir\y.doc`:  "y.doc",
		"a<b>c:d?.txt":  "a_b_c_d_.txt",
		"con.txt":       "_con.txt",
		"  name. . ":    "name",
		"..":            "文件",
		"":              "文件",
		"tab\tname.txt": "tab_name.txt",
	} {
		if got := sanitizeFileName(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	got := sanitizeFileName(long)
	if len(got) > maxFileNameBytes || !strings.HasSuffix(got, ".txt") || !strings.HasPrefix(got, "长长") {
		t.Errorf("long: %q (%d bytes)", got, len(got))
	}
}

func TestResumeWithUnknownTokenDoesNotAsk(t *testing.T) {
	fa := &fakeApprover{decide: func(approvalRequest) bool { return true }}
	_, url, _ := startServer(t, fa)
	ws := dial(t, url, clientHello{Token: "old", Resume: true})
	if m := recv(t, ws); m.Type != msgExpired {
		t.Fatalf("got %+v", m)
	}
	if fa.calls.Load() != 0 {
		t.Fatal("approver asked")
	}
}
