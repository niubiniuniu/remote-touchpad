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

// Modified: with HTTPS, phones still only type "IP:port". Browsers then
// try plain HTTP; on the same port, such requests are answered with a
// redirect to https:// instead of an error.

package main

import (
	"bufio"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

const tlsSniffTimeout = 10 * time.Second

// httpsListener hands out TLS connections; plain HTTP connections on the
// same port get a redirect and are closed.
type httpsListener struct {
	inner  net.Listener
	config *tls.Config
	conns  chan net.Conn
	errs   chan error
	once   sync.Once
	closed chan struct{}
}

func newHTTPSListener(inner net.Listener, config *tls.Config) net.Listener {
	l := &httpsListener{
		inner:  inner,
		config: config,
		conns:  make(chan net.Conn),
		errs:   make(chan error, 1),
		closed: make(chan struct{}),
	}
	go l.acceptLoop()
	return l
}

func (l *httpsListener) acceptLoop() {
	for {
		conn, err := l.inner.Accept()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			select {
			case l.errs <- err:
			case <-l.closed:
			}
			return
		}
		go l.sniff(conn)
	}
}

// peekConn is a connection whose first bytes were already read.
type peekConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// sniff looks at the first byte: 0x16 starts a TLS handshake.
func (l *httpsListener) sniff(conn net.Conn) {
	conn.SetReadDeadline(time.Now().Add(tlsSniffTimeout))
	r := bufio.NewReader(conn)
	first, err := r.Peek(1)
	if err != nil {
		conn.Close()
		return
	}
	conn.SetReadDeadline(time.Time{})
	pc := &peekConn{Conn: conn, r: r}
	if first[0] == 0x16 {
		select {
		case l.conns <- tls.Server(pc, l.config):
		case <-l.closed:
			conn.Close()
		}
		return
	}
	redirectToHTTPS(pc, r)
}

func redirectToHTTPS(conn net.Conn, r *bufio.Reader) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(tlsSniffTimeout))
	req, err := http.ReadRequest(r)
	if err != nil || req.Host == "" {
		return
	}
	target := "https://" + req.Host + req.URL.RequestURI()
	resp := &http.Response{
		StatusCode: http.StatusMovedPermanently,
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header: http.Header{
			"Location":      {target},
			"Cache-Control": {"no-store"},
			"Connection":    {"close"},
		},
		Close: true,
	}
	resp.Write(conn)
}

func (l *httpsListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case err := <-l.errs:
		return nil, err
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *httpsListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.inner.Close()
}

func (l *httpsListener) Addr() net.Addr { return l.inner.Addr() }
