/*
 *    Copyright (c) 2018-2019 Unrud <unrud@outlook.com>
 *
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
 *
 *    You should have received a copy of the GNU General Public License
 *    along with Remote-Touchpad.  If not, see <http://www.gnu.org/licenses/>.
 */

package main

import (
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unrud/remote-touchpad/inputcontrol"
	"github.com/unrud/remote-touchpad/terminal"
	"golang.org/x/net/websocket"
)

const (
	defaultBind   string = ":0"
	version       string = "1.5.6"
	prettyAppName string = "Remote Touchpad"
)

type config struct {
	UpdateRate       uint    `json:"updateRate"`
	ScrollSpeed      float64 `json:"scrollSpeed"`
	MoveSpeed        float64 `json:"moveSpeed"`
	MouseScrollSpeed float64 `json:"mouseScrollSpeed"`
	MouseMoveSpeed   float64 `json:"mouseMoveSpeed"`
	// Modified: file sending from the phone; MaxUpload in bytes.
	FileTransfer bool  `json:"fileTransfer"`
	MaxUpload    int64 `json:"maxUpload"`
}

const (
	commandKeyboardText            byte = 't'
	commandKeyboardKey             byte = 'k'
	commandPointerScrollInProgress byte = 's'
	commandPointerScrollFinished   byte = 'S'
	commandPointerMove             byte = 'm'
	commandPointerButton           byte = 'b'
)

// inputError is a failure to inject input, not a broken command. On
// Windows that happens while UAC or the lock screen is shown (the
// secure desktop); the connection is kept for when it's gone.
type inputError struct {
	err error
}

func (e *inputError) Error() string { return e.err.Error() }
func (e *inputError) Unwrap() error { return e.err }

func asInputError(err error) error {
	if err == nil {
		return nil
	}
	return &inputError{err}
}

// blockedNoticeInterval limits how often the phone is told that input
// is blocked.
const blockedNoticeInterval = 3 * time.Second

// serveCommands runs commands from an approved phone until it leaves or
// sends a broken command.
func serveCommands(ws *websocket.Conn, controller inputcontrol.Controller, controllerName string) {
	var message string
	var lastNotice time.Time
	for {
		if err := websocket.Message.Receive(ws, &message); err != nil {
			return
		}
		err := processCommand(controller, message)
		if err == nil {
			continue
		}
		if _, blocked := err.(*inputError); blocked {
			// Keep the connection; tell the phone now and then.
			if time.Since(lastNotice) >= blockedNoticeInterval {
				lastNotice = time.Now()
				log.Print(fmt.Errorf("%s controller: %w", controllerName, err))
				websocket.JSON.Send(ws, serverMessage{Type: msgBlocked})
			}
			continue
		}
		log.Print(fmt.Errorf("%s controller: %w", controllerName, err))
		return
	}
}

func processCommand(controller inputcontrol.Controller, commandWithArg string) error {
	if len(commandWithArg) == 0 {
		return errors.New("empty command")
	}
	command := commandWithArg[0]
	arg := commandWithArg[1:]
	parseInts := func(s string, targets ...*int) error {
		parts := strings.Split(s, ";")
		if len(parts) != len(targets) {
			return errors.New("wrong number of arguments")
		}
		for i, part := range parts {
			var err error
			if *targets[i], err = strconv.Atoi(part); err != nil {
				return fmt.Errorf("argument %d: %w", i, err)
			}
		}
		return nil
	}
	switch command {
	case commandKeyboardText:
		if !utf8.ValidString(arg) {
			return errors.New("invalid utf-8")
		}
		return asInputError(controller.KeyboardText(arg))
	case commandKeyboardKey:
		var key inputcontrol.Key
		if err := parseInts(arg, (*int)(&key)); err != nil {
			return err
		}
		if key < 0 || key >= inputcontrol.KeyLimit {
			return errors.New("unsupported key")
		}
		return asInputError(controller.KeyboardKey(key))
	case commandPointerScrollInProgress, commandPointerScrollFinished, commandPointerMove:
		var x, y int
		if len(arg) != 0 {
			if err := parseInts(arg, &x, &y); err != nil {
				return err
			}
		}
		switch command {
		case commandPointerScrollInProgress:
			return asInputError(controller.PointerScroll(x, y, false))
		case commandPointerScrollFinished:
			return asInputError(controller.PointerScroll(x, y, true))
		case commandPointerMove:
			return asInputError(controller.PointerMove(x, y))
		default:
			panic("unreachable")
		}
	case commandPointerButton:
		var button inputcontrol.PointerButton
		var pressed int
		if err := parseInts(arg, (*int)(&button), &pressed); err != nil {
			return err
		}
		if button < 0 || button >= inputcontrol.PointerButtonLimit {
			return errors.New("unsupported pointer button")
		}
		return asInputError(controller.PointerButton(button, pressed != 0))
	default:
		return errors.New("unsupported command")
	}
}

func main() {
	// Without a console (the Windows exe started by double click),
	// errors are shown in a message box instead of being lost.
	hasConsole := terminal.SetupConsole()
	fatal := func(v ...any) {
		message := fmt.Sprint(v...)
		if !hasConsole {
			terminal.ShowError(prettyAppName, "启动失败：\r\n\r\n"+message)
		}
		log.Fatal(message)
	}
	terminal.SetTitle(prettyAppName)
	var bind, certFile, keyFile, autostart, downloadDir string
	var maxUploadMB int64
	var showVersion, qrWindow, approval, waitNetwork, httpsFlag bool
	var config config
	flag.BoolVar(&showVersion, "version", false, "show program's version number and exit")
	flag.StringVar(&bind, "bind", defaultBind, "bind server to [HOSTNAME]:PORT")
	flag.BoolVar(&approval, "approval", true, "new devices must be approved on this computer")
	flag.StringVar(&certFile, "cert", "", "file containing TLS certificate")
	flag.StringVar(&keyFile, "key", "", "file containing TLS private key")
	flag.BoolVar(&httpsFlag, "https", false,
		"use HTTPS with a self-made certificate (default: the setting from the window, else HTTP)")
	flag.UintVar(&config.UpdateRate, "update-rate", 30, "number of updates per second")
	flag.Float64Var(&config.MoveSpeed, "move-speed", 1, "move speed multiplier")
	flag.Float64Var(&config.ScrollSpeed, "scroll-speed", 1, "scroll speed multiplier")
	flag.Float64Var(&config.MouseMoveSpeed, "mouse-move-speed", 1, "mouse move speed multiplier")
	flag.Float64Var(&config.MouseScrollSpeed, "mouse-scroll-speed", 1, "mouse scroll speed multiplier")
	flag.BoolVar(&qrWindow, "qr-window", true, "show the QR code in a window (Windows only)")
	flag.StringVar(&autostart, "autostart", "", "on/off: start with Windows for this user, then exit")
	flag.BoolVar(&config.FileTransfer, "file-transfer", true, "approved phones can send files to this computer")
	flag.StringVar(&downloadDir, "download-dir", "", "folder for received files (default: the Downloads folder)")
	flag.Int64Var(&maxUploadMB, "max-upload-mb", 2048, "largest file a phone may send, in MB")
	flag.BoolVar(&waitNetwork, strings.TrimLeft(waitNetworkFlag, "-"), false,
		"wait up to 30 s for a LAN address (used when started with Windows)")
	flag.Bool(strings.TrimLeft(elevatedRelaunchFlag, "-"), false, "(internal) restarted as administrator")
	flag.Parse()
	if showVersion {
		fmt.Println(version)
		return
	}
	// Windows: always run as administrator, so the phone can also control
	// elevated windows. Not elevated: start again via a UAC prompt.
	switch err := ensureElevated(); {
	case errors.Is(err, errRelaunched):
		return
	case errors.Is(err, errNotElevated):
		fatal("需要管理员权限才能运行。\r\n\r\n请重新打开程序，并在弹出的“用户帐户控制”窗口里点“是”。")
	case err != nil:
		fatal("无法以管理员身份启动：", err)
	}
	if autostart != "" {
		var message string
		switch strings.ToLower(autostart) {
		case "on", "true", "1":
			if err := setAutostart(true); err != nil {
				fatal("设置开机自动启动失败：", err)
			}
			message = "已设置开机自动启动"
		case "off", "false", "0":
			if err := setAutostart(false); err != nil {
				fatal("取消开机自动启动失败：", err)
			}
			message = "已取消开机自动启动"
		default:
			fatal("-autostart 只能是 on 或 off")
		}
		if hasConsole {
			fmt.Println(message)
		} else {
			terminal.ShowInfo(prettyAppName, message)
		}
		return
	}
	if certFile != "" && keyFile == "" {
		fatal("TLS private key file missing")
	}
	if certFile == "" && keyFile != "" {
		fatal("TLS certificate file missing")
	}
	// HTTPS: with -cert/-key, or with a self-signed certificate when
	// switched on in the window (saved setting) or with -https.
	useHTTPS := loadSettings().HTTPS
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "https" {
			useHTTPS = httpsFlag
		}
	})
	manualCert := certFile != "" && keyFile != ""
	useTLS := manualCert || useHTTPS
	if maxUploadMB <= 0 {
		config.FileTransfer = false
	}
	config.MaxUpload = maxUploadMB << 20
	if len(inputcontrol.Controllers) == 0 {
		fatal("compiled without controller")
	}
	var controller inputcontrol.Controller
	var controllerName string
	var platformErrs []error
	for _, controllerInfo := range inputcontrol.Controllers {
		controllerName = controllerInfo.Name
		var err error
		controller, err = controllerInfo.Init()
		if err == nil {
			break
		} else {
			wrappedErr := fmt.Errorf("%v controller: %w", controllerName, err)
			if _, ok := errors.AsType[*inputcontrol.UnsupportedPlatformError](err); ok {
				platformErrs = append(platformErrs, wrappedErr)
			} else {
				fatal(wrappedErr)
			}
		}
	}
	if controller == nil {
		fatal(fmt.Errorf("unsupported platform:\n%w", errors.Join(platformErrs...)))
	}
	defer controller.Close()
	var deviceApprover approver = autoApprover{}
	if approval {
		deviceApprover = newPlatformApprover()
	}
	var url string // set below; the QR code holds url + "#" + access code
	auth := newAuthManager(deviceApprover, config, func(code string) {
		fmt.Println("验证码已更换：" + formatAccessCode(code))
		if err := terminal.UpdateQRWindow(code, url+"#"+code); err != nil {
			log.Printf("QR window error: %v", err)
		}
	})
	listener, err := net.Listen("tcp", bind)
	if err != nil {
		fatal(err)
	}
	addr := listener.Addr().(*net.TCPAddr)
	host := ""
	bindHost, _, err := net.SplitHostPort(bind)
	if err != nil {
		fatal(err)
	}
	for _, b := range addr.IP {
		if b != 0 {
			host = bindHost
			break
		}
	}
	if host == "" {
		host = findDefaultHost()
		// Started with Windows, the network may not be up yet.
		for i := 0; waitNetwork && i < 15 && !isLANHost(host); i++ {
			time.Sleep(2 * time.Second)
			host = findDefaultHost()
		}
	}
	port := addr.Port
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.FS(webdataFS)))
	if config.FileTransfer {
		dir := downloadsDir
		if downloadDir != "" {
			dir = func() (string, error) { return downloadDir, nil }
		}
		mux.Handle("/upload", &uploadHandler{
			auth:    auth,
			dir:     dir,
			maxSize: config.MaxUpload,
			onReceived: func(f receivedFile) {
				terminal.ShowReceivedFile(
					fmt.Sprintf("收到文件：%s（来自 %s）· 点击打开文件夹", filepath.Base(f.Path), f.From),
					func() { openInFolder(f.Path) })
			},
		})
	}
	mux.Handle("/ws", websocket.Handler(func(ws *websocket.Conn) {
		if !auth.handshake(ws) {
			return
		}
		serveCommands(ws, controller, controllerName)
	}))
	if useTLS {
		var cert tls.Certificate
		if manualCert {
			cert, err = tls.LoadX509KeyPair(certFile, keyFile)
		} else {
			var dir string
			if dir, err = settingsDir(); err == nil {
				cert, err = selfSignedCert(dir, host)
			}
		}
		if err != nil {
			fatal("无法准备 HTTPS 证书：", err)
		}
		listener = newHTTPSListener(listener, &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		})
	}
	domain := host
	if port != 80 && !useTLS || port != 443 && useTLS {
		domain = net.JoinHostPort(host, strconv.Itoa(port))
	}
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	url = fmt.Sprintf("%s://%s/", scheme, domain)
	accessCode := auth.AccessCode()
	fmt.Println("在手机浏览器输入：" + domain)
	fmt.Println("验证码（用一次后自动更换）：" + formatAccessCode(accessCode))
	fmt.Println(url)
	httpsNote := ""
	if useTLS && !manualCert {
		httpsNote = "已开启 HTTPS：手机第一次打开会提示“不安全”，点“高级”，再点“继续访问”"
		fmt.Println(httpsNote)
	}
	if qrCode, err := terminal.GenerateQRCode(url, terminal.SupportsColor(os.Stdout.Fd())); err == nil {
		fmt.Print(qrCode)
	} else {
		log.Printf("QR code error: %v", err)
	}
	if !hasConsole {
		qrWindow = true // the window is the only way to see and quit the program
	}
	if qrWindow {
		exit := func() {
			controller.Close()
			os.Exit(0)
		}
		// Start again with the same arguments (minus -https, so the
		// saved setting applies), then quit.
		restart := func() {
			exe, err := os.Executable()
			if err == nil {
				err = exec.Command(exe, filterArgs(os.Args[1:], "https", elevatedRelaunchFlag)...).Start()
			}
			if err != nil {
				terminal.ShowError(prettyAppName, "无法重新启动："+err.Error())
				return
			}
			exit()
		}
		options := terminal.QRWindowOptions{
			Title:   prettyAppName,
			Address: domain,
			Code:    accessCode,
			URL:     url + "#" + accessCode,
			OnExit:  exit,
			Note:    httpsNote,
		}
		if autostartSupported() {
			options.Toggles = append(options.Toggles, terminal.Toggle{
				Label: "开机自动启动",
				Get:   autostartEnabled,
				Set:   setAutostart,
			})
		}
		if !manualCert {
			options.Toggles = append(options.Toggles, terminal.Toggle{
				Label: "HTTPS 加密",
				Get:   func() bool { return loadSettings().HTTPS },
				Set: func(on bool) error {
					s := loadSettings()
					s.HTTPS = on
					if err := saveSettings(s); err != nil {
						return err
					}
					if on != useTLS && terminal.Confirm(prettyAppName,
						"需要重新启动程序才能生效，地址会变，手机要重新连接。\r\n\r\n现在重启吗？") {
						restart()
					}
					return nil
				},
			})
		}
		if err := terminal.ShowQRWindow(options); err != nil {
			if !hasConsole {
				fatal("无法打开窗口：", err)
			}
			log.Printf("QR window error: %v", err)
		}
	}
	if !approval {
		fmt.Println("警告：已关闭授权（-approval=false），同一网络里的任何人都能控制这台电脑！")
	}
	fatal(http.Serve(listener, mux))
}
