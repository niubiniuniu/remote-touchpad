package main

import (
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/unrud/remote-touchpad/inputcontrol"
	"golang.org/x/net/websocket"
)

// blockingController fails every input while blocked is set, like
// SendInput while UAC is shown.
type blockingController struct {
	blocked atomic.Bool
	moves   atomic.Int32
}

func (c *blockingController) fail() error {
	if c.blocked.Load() {
		return errors.New("SendInput: Access is denied.")
	}
	return nil
}
func (c *blockingController) Close() error                       { return nil }
func (c *blockingController) KeyboardText(string) error          { return c.fail() }
func (c *blockingController) KeyboardKey(inputcontrol.Key) error { return c.fail() }
func (c *blockingController) PointerButton(inputcontrol.PointerButton, bool) error {
	return c.fail()
}
func (c *blockingController) PointerScroll(int, int, bool) error { return c.fail() }
func (c *blockingController) PointerMove(int, int) error {
	if err := c.fail(); err != nil {
		return err
	}
	c.moves.Add(1)
	return nil
}

func TestBlockedInputKeepsConnection(t *testing.T) {
	c := &blockingController{}
	done := make(chan struct{})
	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		serveCommands(ws, c, "test")
		close(done)
	}))
	defer srv.Close()
	ws, err := websocket.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), "", "http://localhost/")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	c.blocked.Store(true)
	for range 5 {
		websocket.Message.Send(ws, "m1;1")
	}
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	var m serverMessage
	if err := websocket.JSON.Receive(ws, &m); err != nil || m.Type != msgBlocked {
		t.Fatalf("want a blocked notice, got %+v, %v", m, err)
	}
	// Only one notice for the burst.
	ws.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if err := websocket.JSON.Receive(ws, &m); err == nil {
		t.Fatalf("second notice too soon: %+v", m)
	}
	ws.SetReadDeadline(time.Time{})

	// UAC gone: the same connection works again.
	c.blocked.Store(false)
	websocket.Message.Send(ws, "m2;2")
	deadline := time.Now().Add(3 * time.Second)
	for c.moves.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if c.moves.Load() != 1 {
		t.Fatal("move after unblocking not applied")
	}

	// A broken command still ends the connection.
	websocket.Message.Send(ws, "zzz")
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("broken command did not end the connection")
	}
}
