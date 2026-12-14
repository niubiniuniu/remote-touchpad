/*
 *    Copyright (c) 2018-2019, 2023 Unrud <unrud@outlook.com>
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

import InputController, * as inputcontrollerModule from "./inputcontroller.mjs";
import Socket from "./socket.mjs";
import FileSender from "./files.mjs";
import attachChalkTrail from "./chalk.mjs";
import UI from "./ui.mjs";

const url = new URL("ws", location.href);
url.protocol = url.protocol == "http:" ? "ws:" : "wss:";

// The port is random on every start, so a token is kept per host:port.
const TOKEN_KEY = `token:${location.host}`;
const NAME_KEY = "device-name";

const storage = {
    get(key) {
        try { return localStorage.getItem(key) || ""; } catch (e) { return ""; }
    },
    set(key, value) {
        try { localStorage.setItem(key, value); } catch (e) { /* private mode */ }
    },
};

const socket = new Socket(url);
const inputController = new InputController(socket);
const ui = new UI(inputController);
const nameInput = document.getElementById("device-name");
const codeInput = document.getElementById("access-code");
const fileInput = document.getElementById("file-input");

// Kept in memory too: localStorage may not work (private mode).
let currentToken = "";
const fileSender = new FileSender(() => currentToken, document.getElementById("file-list"));
fileInput.addEventListener("change", () => {
    fileSender.add(fileInput.files);
    fileInput.value = "";
});
nameInput.value = storage.get(NAME_KEY);

socket.addEventListener("pending", (event) => {
    ui.showPending(event.detail.code);
});

socket.addEventListener("approved", (event) => {
    storage.set(TOKEN_KEY, event.detail.token);
    currentToken = event.detail.token;
    reconnectAttempt = 0;
    reconnectWhenVisible = false;
    linkDown = false;
    ui.setCanSend(true);
    const config = event.detail.config;
    fileSender.configure(config);
    inputController.configure(config);
    ui.configure(config);
});

socket.addEventListener("rejected", (event) => {
    storage.set(TOKEN_KEY, "");
    currentToken = "";
    reconnectAttempt = 0;
    reconnectWhenVisible = false;
    linkDown = false;
    ui.setCanSend(false);
    ui.showRejected(event.detail.reason, event.detail.wait, event.detail.left);
});

// Reconnect by itself after a dropped connection (Wi-Fi hiccup), a few
// times, before showing "连接已断开".
const RECONNECT_DELAYS = [500, 1000, 2000, 3000, 5000]; // milliseconds
let reconnectAttempt = 0;

// While the page is hidden (other app, file picker, screen off) the
// phone may suspend the network: don't use up the tries then, reconnect
// when the page is shown again.
let reconnectWhenVisible = false;
let linkDown = false; // was connected, connection lost

socket.addEventListener("close", (event) => {
    const token = storage.get(TOKEN_KEY) || currentToken;
    const wasConnected = event.detail.wasReady || reconnectAttempt > 0 || linkDown;
    if (!token || !wasConnected) {
        reconnectAttempt = 0;
        ui.close();
        return;
    }
    linkDown = true;
    if (document.hidden) {
        reconnectWhenVisible = true;
        ui.showConnecting("连接断开，回到页面后自动重连…");
        return;
    }
    if (reconnectAttempt < RECONNECT_DELAYS.length) {
        ui.showConnecting("连接断开，正在重新连接…");
        setTimeout(() => connect("", true), RECONNECT_DELAYS[reconnectAttempt]);
        reconnectAttempt += 1;
        return;
    }
    reconnectAttempt = 0;
    reconnectWhenVisible = true; // try again next time the page is shown
    ui.close();
});

document.addEventListener("visibilitychange", () => {
    if (document.hidden || !reconnectWhenVisible) {
        return;
    }
    reconnectWhenVisible = false;
    reconnectAttempt = 0;
    ui.showConnecting("正在重新连接…");
    connect("", true);
});

socket.addEventListener("blocked", () => {
    ui.showNotice("电脑上正在显示管理员权限确认（UAC）或已锁屏，手机暂时无法操作，请在电脑上处理");
});

// resume: only reconnect with the saved token, never ask the computer.
const connect = (code, resume = false) => {
    const name = nameInput.value.trim();
    storage.set(NAME_KEY, name);
    if (reconnectAttempt === 0) {
        ui.showConnecting();
    }
    socket.connect({token: storage.get(TOKEN_KEY) || currentToken, name: name, code: code,
                    resume: resume});
};

// Ask the computer for approval.
const requestControl = () => {
    connect("");
};

const cleanCode = (value) => value.replace(/\D/g, "").slice(0, 8);

// Log in with the access code shown on the computer.
const connectWithCode = () => {
    const code = cleanCode(codeInput.value);
    if (code.length !== 8) {
        ui.showRequest("请输入电脑上显示的 8 位验证码");
        codeInput.focus();
        return;
    }
    codeInput.value = "";
    renderCode();
    connect(code);
};

const cancelRequest = () => {
    socket.cancel();
    ui.showRequest();
};

nameInput.addEventListener("keydown", (event) => {
    if (event.key === "Enter") {
        requestControl();
    }
});
codeInput.addEventListener("keydown", (event) => {
    if (event.key === "Enter") {
        connectWithCode();
    }
});
// The access code input is invisible over 8 cells, which show its digits.
const codeLabel = document.querySelector("#request .code-cells");
const cells = codeLabel.querySelectorAll(".cell");
const renderCode = () => {
    const code = cleanCode(codeInput.value);
    if (codeInput.value !== code) {
        codeInput.value = code;
    }
    cells.forEach((cell, i) => {
        cell.textContent = code[i] || "";
        cell.classList.toggle("current", i === Math.min(code.length, cells.length - 1));
    });
    codeLabel.classList.remove("invalid");
};
codeInput.addEventListener("input", renderCode);
codeInput.addEventListener("focus", () => codeLabel.classList.add("focused"));
codeInput.addEventListener("blur", () => codeLabel.classList.remove("focused"));
renderCode();
attachChalkTrail(document.getElementById("pad"));

// The QR code on the computer opens this page with the access code
// after "#". Take it out of the address, so it isn't kept in history.
const codeFromAddress = cleanCode(location.hash.substr(1));
if (location.hash) {
    history.replaceState(history.state, "", location.pathname + location.search);
}

if (storage.get(TOKEN_KEY)) {
    // Approved before on this host:port: reconnect without asking.
    connect("", true);
} else if (codeFromAddress.length === 8) {
    connect(codeFromAddress);
} else {
    ui.showRequest();
}

window.app = {
    requestControl: requestControl,
    connectWithCode: connectWithCode,
    showFiles: ui.showFiles.bind(ui),
    goBack: ui.goBack.bind(ui),
    pickFiles: () => fileInput.click(),
    cancelRequest: cancelRequest,
    key: inputController.keyboardKey.bind(inputController),
    text: inputController.keyboardText.bind(inputController),
    toggleFullscreen: ui.toggleFullscreen.bind(ui),
    showTextInput: ui.showTextInput.bind(ui),
    showKeys: ui.showKeys.bind(ui),
    setKeysPage: ui.setKeysPage.bind(ui),
};
for (const name in inputcontrollerModule) {
    if (name.startsWith("KEY_")) {
        window.app[name] = inputcontrollerModule[name];
    }
}
