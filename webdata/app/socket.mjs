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

// Modified: the phone asks for access and the computer approves it,
// instead of a shared secret in the URL.
//
// Protocol: after connecting, the phone sends {token, name, code, resume},
// resume meaning: reconnect with the token only, answer "expired" if it
// is unknown instead of asking the computer. Code is the access code
// shown on the computer (one-time), or empty to
// ask for approval. The server answers with JSON messages of a "type":
//   pending  {code}           waiting for approval, code is the check code
//   approved {token, config}  commands may be sent from now on
//   denied | timeout | busy | cooldown {wait} | badcode {left} | locked {wait} | expired
// After approval the server may send:
//   blocked   the computer refused input (UAC prompt, lock screen)

export default class Socket extends EventTarget {
    #url;
    #ws = null;
    #ready = false;

    constructor(url) {
        super();
        this.#url = url;
    }

    #emit(name, detail = {}) {
        this.dispatchEvent(new CustomEvent(name, {detail: detail}));
    }

    connect(hello) {
        this.cancel();
        this.#ready = false;
        let finished = false;
        const ws = new WebSocket(this.#url);
        this.#ws = ws;
        ws.addEventListener("open", () => {
            ws.send(JSON.stringify(hello));
        });
        ws.addEventListener("message", (event) => {
            if (ws !== this.#ws) {
                return;
            }
            let message;
            try {
                message = JSON.parse(event.data);
            } catch (e) {
                ws.close();
                throw (e);
            }
            if (this.#ready) {
                if (message.type === "blocked") {
                    this.#emit("blocked");
                }
                return;
            }
            if (message.type === "pending") {
                this.#emit("pending", {code: message.code});
            } else if (message.type === "approved") {
                this.#ready = true;
                this.#emit("approved", {token: message.token, config: message.config});
            } else {
                finished = true;
                this.#emit("rejected", {
                    reason: message.type, wait: message.wait || 0, left: message.left || 0});
            }
        });
        ws.addEventListener("close", () => {
            if (ws !== this.#ws) {
                return;
            }
            const wasReady = this.#ready;
            this.#ws = null;
            this.#ready = false;
            if (!finished) {
                this.#emit("close", {wasReady: wasReady});
            }
        });
    }

    // Stops a connection without reporting it (e.g. the user cancels a
    // request); the server then closes its dialog.
    cancel() {
        const ws = this.#ws;
        this.#ws = null;
        this.#ready = false;
        if (ws) {
            ws.close();
        }
    }

    send(message) {
        if (this.#ready) {
            this.#ws.send(message);
        }
    }
}
