/*
 *    This file is part of Remote-Touchpad.
 *
 *    Remote-Touchpad is free software: you can redistribute it and/or modify
 *    it under the terms of the GNU General Public License as published by
 *    the Free Software Foundation, either version 3 of the License, or
 *    (at your option) any later version.
 */

// Modified: send files from the phone to the computer's Downloads
// folder, one after another, with progress. See upload.go.

const formatSize = (n) => {
    if (n >= 1 << 30) return (n / (1 << 30)).toFixed(1) + " GB";
    if (n >= 1 << 20) return (n / (1 << 20)).toFixed(1) + " MB";
    if (n >= 1 << 10) return Math.round(n / (1 << 10)) + " KB";
    return n + " B";
};

export default class FileSender {
    #getToken;
    #list;
    #queue = [];
    #busy = false;
    #maxUpload = 0;

    constructor(getToken, list) {
        this.#getToken = getToken;
        this.#list = list;
    }

    configure(config) {
        this.#maxUpload = config.maxUpload || 0;
    }

    #addItem(file) {
        const item = document.createElement("li");
        const name = document.createElement("div");
        name.className = "file-name";
        name.textContent = file.name;
        const progress = document.createElement("progress");
        progress.max = 1;
        progress.value = 0;
        const status = document.createElement("div");
        status.className = "file-status";
        status.textContent = `${formatSize(file.size)}，等待发送`;
        item.append(name, progress, status);
        this.#list.prepend(item);
        return {
            file: file,
            progress: progress,
            setStatus: (text, state = "") => {
                status.textContent = text;
                item.className = state;
            },
        };
    }

    add(files) {
        for (const file of files) {
            const entry = this.#addItem(file);
            if (this.#maxUpload && file.size > this.#maxUpload) {
                entry.progress.remove();
                entry.setStatus(`文件太大，最大 ${formatSize(this.#maxUpload)}`, "failed");
                continue;
            }
            this.#queue.push(entry);
        }
        this.#next();
    }

    #next() {
        if (this.#busy || this.#queue.length === 0) {
            return;
        }
        this.#busy = true;
        const entry = this.#queue.shift();
        const size = formatSize(entry.file.size);
        const xhr = new XMLHttpRequest();
        xhr.open("PUT", "upload");
        xhr.setRequestHeader("X-Token", this.#getToken());
        xhr.setRequestHeader("X-File-Name", encodeURIComponent(entry.file.name));
        xhr.upload.addEventListener("progress", (event) => {
            if (event.lengthComputable && event.total > 0) {
                entry.progress.value = event.loaded / event.total;
                entry.setStatus(`${size}，已发送 ${Math.floor(100 * event.loaded / event.total)}%`);
            }
        });
        xhr.addEventListener("load", () => {
            let answer = {};
            try {
                answer = JSON.parse(xhr.responseText);
            } catch (e) { /* not JSON */ }
            if (xhr.status === 200) {
                entry.progress.value = 1;
                entry.setStatus(`${size}，已存到电脑：${answer.name}`, "done");
            } else {
                entry.setStatus(answer.error || `发送失败（${xhr.status}）`, "failed");
            }
        });
        xhr.addEventListener("error", () => {
            entry.setStatus("网络错误，发送失败", "failed");
        });
        xhr.addEventListener("loadend", () => {
            this.#busy = false;
            this.#next();
        });
        entry.setStatus(`${size}，正在发送…`);
        xhr.send(entry.file);
    }
}
