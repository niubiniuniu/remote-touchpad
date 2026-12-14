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

import Keyboard from "./keyboard.mjs";
import Mouse from "./mouse.mjs";
import Touchpad from "./touchpad.mjs";
import * as compat from "./compat.mjs";

const IGNORE_CLICK_AFTER_TOUCH_DURATION = 1000; // milliseconds
const CLICK_VIBRATION_PATTERN = [10];

const buttons = document.querySelectorAll("button");
const scenes = document.querySelectorAll("body > .scene");
const openingScene = document.getElementById("opening");
const closedScene = document.getElementById("closed");
const requestScene = document.getElementById("request");
const pendingScene = document.getElementById("pending");
const pendingCode = document.getElementById("pending-code");
const rejectedScene = document.getElementById("rejected");
const rejectedMessage = document.getElementById("rejected-message");
const requestError = document.getElementById("request-error");
const codeCells = document.querySelector("#request .code-cells");
const filesScene = document.getElementById("files");
const openingMessage = document.getElementById("opening-message");
const filesLinkStatus = document.getElementById("files-link-status");
const notice = document.getElementById("notice");
const BACK_FALLBACK_DELAY = 300; // milliseconds
const NOTICE_DURATION = 5000; // milliseconds
const filesButton = document.getElementById("files-button");

const REJECTED_MESSAGES = {
    denied: () => "电脑拒绝了你的申请",
    timeout: () => "电脑上没有人处理，申请已超时",
    busy: () => "电脑上还有别的申请在等待，请稍后再试",
    cooldown: (wait) => `申请刚被拒绝过，请 ${wait} 秒后再试`,
};

// Shown on the request page, next to the access code field.
const CODE_MESSAGES = {
    badcode: (wait, left) => `验证码不对，还能再试 ${left} 次。验证码用过一次就会更换，请看电脑上最新的`,
    locked: (wait) => `输错次数太多，请 ${wait} 秒后再试`,
    expired: () => "连接已失效（电脑上的程序重启过），请重新输入验证码或申请授权",
};
const padScene = document.getElementById("pad");
const keysScene = document.getElementById("keys");
const keysPages = keysScene.querySelectorAll(":scope > .page");
const textInputScene = document.getElementById("text-input");
const textInput = textInputScene.querySelector("textarea");
const mouseScene = document.getElementById("mouse");
const sendText = document.getElementById("send-text");

export default class UI {
    #activeScene = null;
    #authScene = openingScene; // shown until approved
    #noticeTimer = null;
    // Files go over their own HTTP requests and only need the token, so
    // the files page stays usable while the touchpad connection is down
    // (e.g. after the browser was in the background for the file picker).
    #canSend = false;
    #keysActiveName = "";
    #ready = false;
    #closed = false;
    #ignoreClickUntilTimeStamp = Number.MIN_VALUE;
    #inputController;
    #mouse;
    #keyboard;
    #touchpad;

    constructor(inputController) {
        this.#inputController = inputController;
        this.#mouse = new Mouse(inputController, mouseScene);
        this.#keyboard = new Keyboard(inputController,
            () => this.#activeScene?.classList.contains("keyboard-input"));
        this.#touchpad = new Touchpad(inputController,
            (target) => target.classList.contains("touch-input"));
        document.addEventListener("mousedown", this.#handleMousedown.bind(this));
        document.addEventListener("touchend", this.#handleTouchend.bind(this));
        textInput.addEventListener("input", () => { this.#updateTextInput(); });
        sendText.addEventListener("click", this.#handleSendText.bind(this));
        window.addEventListener("popstate", () => { this.#update(); });
        compat.addFullscreenchangeEventListener(() => { this.#update(); });
        compat.addPointerlockchangeEventListener(() => { this.#update(); });
        for (const button of buttons) {
            button.setAttribute("tabindex", "-1");
            button.addEventListener("click", this.#handleButtonClick.bind(this));
        }
        this.#update();
    }

   configure(config) {
        filesButton.classList.toggle("hidden", !config.fileTransfer);
        this.#mouse.configure(config);
        this.#keyboard.configure(config);
        this.#touchpad.configure(config);
        if (!this.#closed) {
            this.#ready = true;
        }
        this.#update();
    }

    close() {
        this.#ready = false;
        this.#closed = true;
        this.#update();
    }

    #showAuth(scene) {
        this.#ready = false;
        this.#closed = false;
        this.#authScene = scene;
        this.#update();
    }

    showConnecting(message = "正在连接…") {
        openingMessage.textContent = message;
        this.#showAuth(openingScene);
    }

    setCanSend(canSend) {
        this.#canSend = canSend;
        this.#update();
    }

    // A short message over whatever is shown, e.g. while UAC blocks input.
    showNotice(text) {
        notice.textContent = text;
        notice.classList.remove("hidden");
        clearTimeout(this.#noticeTimer);
        this.#noticeTimer = setTimeout(() => notice.classList.add("hidden"), NOTICE_DURATION);
    }

    showRequest(error = "") {
        requestError.textContent = error;
        requestError.classList.toggle("hidden", !error);
        codeCells.classList.toggle("invalid", !!error);
        this.#showAuth(requestScene);
    }

    showPending(code) {
        pendingCode.textContent = code;
        this.#showAuth(pendingScene);
    }

    showRejected(reason, wait, left) {
        if (CODE_MESSAGES[reason]) {
            this.showRequest(CODE_MESSAGES[reason](wait, left));
            return;
        }
        const message = REJECTED_MESSAGES[reason];
        rejectedMessage.textContent = message ? message(wait) : "申请失败";
        this.#showAuth(rejectedScene);
    }

    #handleTouchend(event) {
        // HACK: event.preventDefault doesn't reliably stop click events in Firefox (112)
        this.#ignoreClickUntilTimeStamp = event.timeStamp + IGNORE_CLICK_AFTER_TOUCH_DURATION;
    }
    
    #handleMousedown(event) {
        if (this.#activeScene != mouseScene && event.buttons == 1 &&
            this.#ignoreClickUntilTimeStamp <= event.timeStamp &&
            event.target.classList.contains("mouse-input")) {
            compat.requestPointerLock(mouseScene);
        }
    }

    #updateTextInput(newValue = null) {
        if (newValue != null) {
            textInput.value = newValue;
        }
        sessionStorage.setItem("text-input", textInput.value);
        sendText.classList.toggle("ready", !!textInput.value);
        textInput.focus();
    }

    #handleButtonClick(event) {
        // currentTarget: the button, also when an icon inside was touched
        const button = event.currentTarget;
        button.classList.add("click");
        setTimeout(() => button.classList.remove("click"), 0);
        compat.vibrate(CLICK_VIBRATION_PATTERN);
    }

    #handleSendText() {
        if (textInput.value) {
            // normalize line endings
            const text = textInput.value.replace(/\r\n?/g, "\n");
            this.#inputController.keyboardText(text);
            this.#updateTextInput("");
        } else {
            textInput.focus();
        }
    }

    // Back to the previous page (touchpad, or the text page from keys).
    // Some in-app browsers (WeChat) ignore history.back() or don't fire
    // popstate; then the page is switched here.
    goBack() {
        const before = history.state;
        if (!before) {
            this.#update();
            return;
        }
        history.back();
        setTimeout(() => {
            if (history.state === before) {
                const parent = before.startsWith("keys:text-input") ? "text-input" : null;
                history.replaceState(parent, "");
                this.#update();
            }
        }, BACK_FALLBACK_DELAY);
    }

    #showScene(scene) {
        this.#activeScene = scene;
        if (compat.fullscreenElement() && !scene.classList.contains("allow-fullscreen")) {
            compat.exitFullscreen();
        }
        if (compat.pointerLockElement() && this.#activeScene != mouseScene) {
            compat.exitPointerLock();
        }
        textInput.value = "";
        for (const otherScene of scenes) {
            otherScene.classList.toggle("hidden", otherScene != scene);
        }
    }

    setKeysPage(index, relative = false) {
        if (relative) {
            for (let i = 0; i < keysPages.length && keysPages[i].classList.contains("hidden");
                 i += 1, index += 1);
        }
        index = ((index % keysPages.length) + keysPages.length) % keysPages.length;
        sessionStorage.setItem(this.#keysActiveName, index);
        for (let i = 0; i < keysPages.length; i += 1) {
            keysPages[i].classList.toggle("hidden", i != index);
        }
    }

    showKeys(name = "", defaultPageIndex = 0) {
        this.#showScene(keysScene);
        this.#keysActiveName = "keys" + (name ? ":" + name : "");
        let pageIndex = parseInt(sessionStorage.getItem(this.#keysActiveName));
        if (isNaN(pageIndex)) {
            pageIndex = defaultPageIndex;
        }
        this.setKeysPage(pageIndex);
        if (history.state != this.#keysActiveName) {
            history.pushState(this.#keysActiveName, "");
        }
    }

    showTextInput() {
        this.#showScene(textInputScene);
        this.#updateTextInput(sessionStorage.getItem("text-input") || "");
        if (history.state != "text-input") {
            history.pushState("text-input", "");
        }
    }

    showFiles() {
        this.#showScene(filesScene);
        if (history.state != "files") {
            history.pushState("files", "");
        }
    }

    toggleFullscreen() {
        if (compat.fullscreenElement()) {
            compat.exitFullscreen();
        } else {
            compat.requestFullscreen(document.documentElement, {navigationUI: "hide"});
        }
    }

    #update() {
        const fullscreenEnabled = compat.fullscreenEnabled();
        for (const element of document.querySelectorAll(".visble-if-fullscreen-enabled")) {
            element.classList.toggle("hidden", !fullscreenEnabled);
        }
        filesLinkStatus.classList.toggle("hidden", this.#ready);
        if (!this.#ready && history.state == "files" && this.#canSend) {
            this.#showScene(filesScene);
        } else if (!this.#ready) {
            this.#showScene(this.#closed ? closedScene : this.#authScene);
        } else if (compat.pointerLockElement()) {
            this.#showScene(mouseScene);
        } else if ((history.state || "").split(":")[0] == "keys") {
            this.showKeys(history.state.substr("keys:".length));
        } else if (history.state == "text-input") {
            this.showTextInput();
        } else if (history.state == "files") {
            this.showFiles();
        } else {
            this.#showScene(padScene);
        }
    }
}
