// draw.js: a picture: shapes, and the names and numbers on them. Everything in it is placed in
// pixels. A picture only describes itself (see view.js), so web/logic_test.js can look at it.
(function (root) {
  "use strict";
  const L = root.EcoLogic || require("./logic.js");
  const h = root.EcoView ? root.EcoView.h : function (tag, attrs, ...kids) { return { tag: tag, attrs: attrs || {}, kids: kids.flat(Infinity) }; };
  const px = function (x) { return Math.round(x * 10) / 10; };

  const SMALLEST = 10.5; // pixels, of a label's letters

  // widthOf is the width of a text in the narrow letters of the labels.
  let pen = null;
  const known = new Map();
  function widthOf(text, size, bold) {
    if (typeof document === "undefined") return 0.47 * size * text.length; // about, for the tests
    const key = (bold ? "b" : "") + text;
    if (!known.has(key)) {
      pen = pen || document.createElement("canvas").getContext("2d");
      const font = getComputedStyle(document.documentElement).getPropertyValue("--narrow");
      pen.font = (bold ? 600 : 500) + " 100px " + font;
      if ("fontStretch" in pen) pen.fontStretch = "semi-condensed";
      if (known.size > 5000) known.clear();
      known.set(key, pen.measureText(text).width / 100);
    }
    return known.get(key) * size;
  }

  class Picture {
    constructor(width, height) {
      this.width = width;
      this.height = height;
      this.shapes = [];
      this.texts = [];
    }

    // --- Shapes. A colour is a name from app.css: p1, p2, p3, mark, burn. ---

    fill(d, colour) {
      const last = this.shapes[this.shapes.length - 1];
      if (last && last.colour === colour) last.d += d; // one shape instead of many
      else this.shapes.push({ d: d, colour: colour });
      return this;
    }

    rect(x, y, w, h, colour) {
      if (h <= 0 || w <= 0) return this;
      return this.fill("M" + px(x) + " " + px(y) + "h" + px(w) + "v" + px(Math.max(0.6, h)) + "h" + px(-w) + "z", colour);
    }

    // area fills between two lines of points [x, y].
    area(top, bottom, colour) {
      const p = function (q) { return px(q[0]) + " " + px(q[1]); };
      return this.fill("M" + top.map(p).join("L") + "L" + bottom.slice().reverse().map(p).join("L") + "z", colour);
    }

    // ribbon leads a piece of the stream from one column to the next: from height ya at xa to
    // height yb at xb. It is h high, and hb at its end.
    ribbon(xa, ya, xb, yb, h, colour, hb) {
      const m = px((xa + xb) / 2), end = hb === undefined ? h : hb;
      if (h <= 0 && end <= 0) return this;
      return this.fill("M" + px(xa) + " " + px(ya) + "C" + m + " " + px(ya) + " " + m + " " + px(yb) + " " + px(xb) + " " + px(yb) + "V" + px(yb + end) +
        "C" + m + " " + px(yb + end) + " " + m + " " + px(ya + h) + " " + px(xa) + " " + px(ya + h) + "z", colour);
    }

    // line draws through points. null ends it, and the next point begins it anew. o.w is its
    // width, o.dash its dashes, o.colour ink or hair.
    line(points, o) {
      const s = o || {};
      this.shapes.push({ line: true, colour: s.colour || "ink", w: s.w || 1, dash: s.dash,
        d: points.map(function (q, i) { return q ? (i && points[i - 1] ? "L" : "M") + px(q[0]) + " " + px(q[1]) : ""; }).join("") });
      return this;
    }

    // --- Words ---

    // text puts a small text at a place. o: right (its right edge is at x), cls, style, href.
    text(x, y, text, o) {
      const s = o || {}, side = s.right ? "right:" + px(this.width - x) : "left:" + px(x);
      this.texts.push(h(s.href ? "a" : "span", { class: "t " + (s.cls || ""), style: side + "px;top:" + px(y) + "px;" + (s.style || ""), href: s.href, title: s.title, onclick: s.onclick }, text));
      return this;
    }

    // band is one piece of the picture with its name and its watts. All of it is a link.
    //   o: name, value, note (a line below, if there is room), title (on hover), href,
    //      on (stands out), few (steps back), ink ("on" + the colour under the text),
    //      left (the text starts there), key
    band(x, y, w, h, colour, o) {
      if (colour) this.rect(x, y, w, h, colour);
      if (o && o.name && h >= 9) this.label(x, y, w, h, Object.assign({ ink: colour === "mark" ? "onmark" : colour === "burn" ? "onburn" : "" }, o));
      return this;
    }

    label(x, y, w, height, o) {
      const tall = height > 46, left = o.left === undefined ? 12 : o.left, room = w - left - (o.right === undefined ? 12 : o.right);
      const most = height < 17 ? Math.max(SMALLEST, 0.92 * height) : o.size || 15, value = o.value ? widthOf(o.value, most, o.on) + 0.7 * most : 0;
      let name = o.name, need = widthOf(name, most, o.on) + value;
      const two = tall && o.value && need > 1.15 * room; // a long name gets the line for itself, the value goes below
      if (two) need -= value;
      if (need * SMALLEST > room * most && L.ending(name) !== name) { // too long in any size: the end says more than the beginning
        name = "…" + L.ending(name);
        need += widthOf(name, most, o.on) - widthOf(o.name, most, o.on);
      }
      const size = need > room ? Math.max(SMALLEST, most * room / need) : most;
      const cls = ["band", tall ? "tall" : "", two ? "two" : "", o.on ? "on" : "", o.few ? "few" : "", o.ink || "", o.cls || ""].filter(Boolean).join(" ");
      this.texts.push(h_(o, { key: o.key, class: cls, title: o.title, href: o.href, onclick: o.onclick,
        style: "left:" + px(x) + "px;top:" + px(y) + "px;width:" + px(w) + "px;height:" + px(height) + "px;padding-left:" + left + "px;padding-right:" + (o.right === undefined ? 12 : o.right) + "px" + (size !== 15 ? ";font-size:" + px(size) + "px" : "") },
      [h("span", { class: "n" }, h("span", null, name), o.value ? h("b", null, o.value) : null), o.note && height > (two ? 94 : 74) ? h("small", null, o.note) : null]));
      return this;
    }

    // scale shows how high an amount is. colour is ink, or onmark on yellow.
    scale(x, y, height, words, colour) {
      const o = { w: 1.75, colour: colour || "ink" };
      this.line([[x, y], [x, y + height]], o).line([[x - 4, y], [x + 4, y]], o).line([[x - 4, y + height], [x + 4, y + height]], o);
      return this.text(x + 12, y + height / 2 - 9, words, { cls: colour });
    }

    node(attrs) {
      const shapes = this.shapes.map(function (s) {
        return s.line ? h("path", { class: "l-" + s.colour, d: s.d, "stroke-width": s.w, "stroke-dasharray": s.dash }) : h("path", { class: "f-" + s.colour, d: s.d });
      });
      return h("div", Object.assign({ class: "pic", style: "height:" + px(this.height) + "px" }, attrs), h("svg", { width: this.width, height: px(this.height), "aria-hidden": "true" }, shapes), this.texts);
    }
  }

  const h_ = function (o, attrs, kids) { return h(o.href ? "a" : "div", attrs, kids); };

  const D = { Picture, widthOf };
  if (typeof module !== "undefined" && module.exports) module.exports = D;
  else root.EcoDraw = D;
})(typeof window !== "undefined" ? window : globalThis);
