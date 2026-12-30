// view.js: puts a page on the screen. A page is described with h(), and patch() changes
// only what differs from what is there. So a picture can be drawn again every second, and the
// keyboard focus, a selection or an open list stay where they are.
(function (root) {
  "use strict";
  const SVG = ["svg", "path", "g"];

  // h describes an element: its tag, its attributes and what is in it (texts, elements or
  // lists of them; null and false are left out). An attribute "onclick" is a function. The
  // attribute "key" says which element it is when others come and go around it.
  function h(tag, attrs, ...kids) {
    return { tag: tag, attrs: attrs || {}, kids: kids.flat(Infinity).filter(function (k) { return k !== null && k !== undefined && k !== false; }) };
  }

  function create(want) {
    if (typeof want !== "object") return document.createTextNode(String(want));
    return SVG.includes(want.tag) ? document.createElementNS("http://www.w3.org/2000/svg", want.tag) : document.createElement(want.tag);
  }

  // fits says whether an element that is there can become the wanted one.
  function fits(node, want) {
    if (typeof want !== "object") return node.nodeType === 3;
    return node.nodeType === 1 && node.localName === want.tag && (node.ecoKey || "") === (want.attrs.key || "");
  }

  function update(node, want) {
    if (typeof want !== "object") {
      if (node.data !== String(want)) node.data = String(want);
      return;
    }
    const old = node.ecoAttrs || {}, now = want.attrs;
    for (const name in old) if (!(name in now)) set(node, name, null);
    for (const name in now) if (old[name] !== now[name] && name !== "value") set(node, name, now[name]);
    node.ecoAttrs = now;
    patch(node, want.kids);
    // Somebody can change the value of a field, so it is always compared with the field itself.
    // It comes last, because a list needs its choices before one of them can be its value.
    if ("value" in now) set(node, "value", now.value);
  }

  function set(node, name, value) {
    if (name === "key") node.ecoKey = value;
    else if (name.startsWith("on")) node[name] = value;
    else if (name === "value") { // what somebody is typing stays
      if (document.activeElement !== node && node.value !== String(value)) node.value = value;
    } else if (value === null || value === undefined || value === false) node.removeAttribute(name);
    else node.setAttribute(name, value === true ? "" : value);
  }

  // patch makes the children of an element look like the description.
  function patch(parent, kids) {
    let at = parent.firstChild;
    for (const want of kids) {
      let node = at;
      if (want.attrs && want.attrs.key) while (node && !fits(node, want)) node = node.nextSibling;
      if (!node || !fits(node, want)) {
        node = create(want);
        parent.insertBefore(node, at);
      } else if (node !== at) {
        parent.insertBefore(node, at);
      } else {
        at = at.nextSibling;
      }
      update(node, want);
    }
    while (at) {
      const next = at.nextSibling;
      at.remove();
      at = next;
    }
  }

  root.EcoView = { h, patch };
})(typeof window !== "undefined" ? window : globalThis);
