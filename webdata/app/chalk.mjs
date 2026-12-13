/*
 *    This file is part of Remote-Touchpad.
 *
 *    Remote-Touchpad is free software: you can redistribute it and/or modify
 *    it under the terms of the GNU General Public License as published by
 *    the Free Software Foundation, either version 3 of the License, or
 *    (at your option) any later version.
 */

// Modified: fingers leave a short, fading chalk trail on the touchpad,
// so it's visible that touches arrive. Only looks; the touchpad logic is
// in touchpad.mjs. Off with "reduce motion".

const MIN_DISTANCE = 7; // pixels between dots
const MAX_DOTS = 70;

export default function attachChalkTrail(pad) {
    const layer = pad.querySelector(".chalk-layer");
    const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
    const last = new Map(); // pointerId -> {x, y}

    const dot = (x, y) => {
        if (layer.childElementCount >= MAX_DOTS) {
            layer.firstElementChild.remove();
        }
        const element = document.createElement("div");
        element.className = "chalk-dot";
        element.style.left = x + "px";
        element.style.top = y + "px";
        element.addEventListener("animationend", () => element.remove());
        layer.append(element);
    };

    const handle = (event) => {
        if (event.pointerType !== "touch" || event.target !== pad) {
            return;
        }
        pad.classList.add("used");
        if (reducedMotion.matches) {
            return;
        }
        const rect = pad.getBoundingClientRect();
        const x = event.clientX - rect.left;
        const y = event.clientY - rect.top;
        const previous = last.get(event.pointerId);
        if (event.type === "pointermove" && previous &&
            Math.hypot(x - previous.x, y - previous.y) < MIN_DISTANCE) {
            return;
        }
        last.set(event.pointerId, {x: x, y: y});
        dot(x, y);
    };

    pad.addEventListener("pointerdown", handle, {passive: true});
    pad.addEventListener("pointermove", handle, {passive: true});
    const forget = (event) => last.delete(event.pointerId);
    pad.addEventListener("pointerup", forget, {passive: true});
    pad.addEventListener("pointercancel", forget, {passive: true});
}
