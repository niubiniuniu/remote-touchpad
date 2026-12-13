package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestFilterArgs(t *testing.T) {
	got := filterArgs([]string{"-https", "-autostart", "on", "-max-upload-mb", "500",
		"--https=false", "-elevated-relaunch", "-download-dir", `D:\作业 文件`},
		"https", "autostart", elevatedRelaunchFlag)
	want := []string{"-max-upload-mb", "500", "-download-dir", `D:\作业 文件`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if loadSettings().HTTPS {
		t.Fatal("default must be HTTP")
	}
	if err := saveSettings(settings{HTTPS: true}); err != nil {
		t.Fatal(err)
	}
	if !loadSettings().HTTPS {
		t.Fatal("setting not kept")
	}
}

func leafOf(t *testing.T, c tls.Certificate) *x509.Certificate {
	t.Helper()
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

func TestSelfSignedCertKeptAndRenewed(t *testing.T) {
	dir := t.TempDir()
	c1, err := selfSignedCert(dir, "192.168.1.101")
	if err != nil {
		t.Fatal(err)
	}
	l1 := leafOf(t, c1)
	if l1.VerifyHostname("192.168.1.101") != nil || l1.VerifyHostname("localhost") != nil {
		t.Fatalf("hosts: %v %v", l1.IPAddresses, l1.DNSNames)
	}
	// Same address: the same certificate (phones accepted it already).
	c2, _ := selfSignedCert(dir, "192.168.1.101")
	if !bytes.Equal(c1.Certificate[0], c2.Certificate[0]) {
		t.Fatal("certificate made again for the same address")
	}
	// The computer got another address: a new certificate listing it.
	c3, _ := selfSignedCert(dir, "10.0.0.7")
	if bytes.Equal(c1.Certificate[0], c3.Certificate[0]) || leafOf(t, c3).VerifyHostname("10.0.0.7") != nil {
		t.Fatal("not renewed for the new address")
	}
}

func TestHTTPSListenerServesTLSAndRedirectsHTTP(t *testing.T) {
	cert, err := selfSignedCert(t.TempDir(), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := newHTTPSListener(inner, &tls.Config{Certificates: []tls.Certificate{cert}})
	defer l.Close()
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil {
			t.Error("request without TLS reached the handler")
		}
		io.WriteString(w, "hello "+r.URL.Path)
	}))
	addr := l.Addr().String()

	// HTTPS works (certificate checked like a phone that accepted it).
	pool := x509.NewCertPool()
	pool.AddCert(leafOf(t, cert))
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	resp, err := client.Get("https://" + addr + "/files")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "hello /files" {
		t.Fatalf("body %q", body)
	}

	// Plain HTTP on the same port: redirect to https, same path.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err = noFollow.Get("http://" + addr + "/a/b?c=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMovedPermanently ||
		resp.Header.Get("Location") != "https://"+addr+"/a/b?c=1" {
		t.Fatalf("got %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Garbage that is neither: closed, the listener keeps working.
	c, _ := net.Dial("tcp", addr)
	c.Write([]byte("\x00\x01\x02 nonsense\r\n\r\n"))
	c.Close()
	resp, err = client.Get("https://" + addr + "/again")
	if err != nil || !strings.Contains(func() string { b, _ := io.ReadAll(resp.Body); return string(b) }(), "/again") {
		t.Fatalf("listener broken after garbage: %v", err)
	}
}
