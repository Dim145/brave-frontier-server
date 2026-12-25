// Admin: comfort of the workshop forms (bulk upload, folded groups, framing, anchor, sprite
// preview), loaded by admin.js on the pages that have one of them. Every form works without it.

let $, $$, t;

export default (kit) => {
  ({ $, $$, t } = kit);
  bulkFiles();
  foldFollow();
  crops();
  anchors();
  spriteLive();
};

// ---- Workshop: files uploaded all at once (batch UN1) --------------------------------------
// The zone (data-bulk) takes the dragged or chosen files. Each goes to the slot its name
// designates (data-match of the data-slot rows: the server's expression), otherwise to the one
// chosen; role_<n> goes with the form ("-": do not send it) and role_<n>_name names the file it
// designates. Without script, the server recognises the names itself.
function bulkFiles() {
  const box = $("[data-bulk]");
  if (!box) return;
  const input = $("input[type=file]", box);
  const zone = $("[data-drop]", box);
  const list = $("[data-bulk-list]", box);
  // The status region exists from the first render (a region created with its text is not announced).
  const status = $("[data-bulk-status]", box);
  const form = input && input.form;
  if (!input || !zone || !list || !form) return;
  const root = box.closest("[data-bulk-root]") || document;
  const slots = $$("[data-slot]", root).map((li) => {
    let re = null;
    try { re = li.dataset.match ? new RegExp(li.dataset.match, "i") : null; } catch { re = null; }
    return { li, name: li.dataset.slot, label: li.dataset.slotLabel, target: li.dataset.target, re };
  });
  const bySlot = Object.fromEntries(slots.map((sl) => [sl.name, sl]));
  const note = $("[data-bulk-count]", form);
  const noteText = note ? note.textContent : "";
  const size = (n) => n < 1048576 ? Math.max(1, Math.round(n / 1024)) + t(" KiB", " Kio") :
    t((n / 1048576).toFixed(1) + " MiB", (n / 1048576).toFixed(1).replace(".", ",") + " Mio");
  const known = (file) => { const hits = slots.filter((sl) => sl.re && sl.re.test(file.name)); return hits.length === 1 ? hits[0].name : ""; };
  const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
  const plural = (n, one, many) => n > 1 ? many : one;
  let roles = [];

  // The number of files that will go with the form, in the save bar.
  function count() {
    if (!note) return;
    const rows = $$("input[type=file]:is([name^=file_],[name^=images_])", form).filter((i) => i.files && i.files.length).length;
    const n = rows + roles.filter((r) => r && r !== "-").length;
    note.textContent = n ? t(`${n} ${plural(n, "file attached", "files attached")}: ${plural(n, "it goes", "they go")} with the draft, in one write.`,
      `${n} ${plural(n, "fichier joint", "fichiers joints")} : ${plural(n, "il part", "ils partent")} avec le brouillon, en une écriture.`) : noteText;
  }

  function render(focus) {
    const files = Array.from(input.files || []);
    list.replaceChildren();
    for (const sl of slots) {
      sl.li.classList.toggle("is-incoming", false);
      const old = $(".at-slot-incoming", sl.li);
      if (old) old.replaceWith();
    }
    list.hidden = !files.length;
    if (!files.length) { if (status) status.textContent = ""; count(); return; }
    const per = {};
    roles.forEach((r, i) => { if (r && r !== "-") (per[r] = per[r] || []).push(i); });
    const unknown = roles.filter((r) => !r).length;
    const doubles = Object.values(per).filter((v) => v.length > 1).length;
    const summary = status || el("p", "at-sent-summary");
    summary.textContent = t(`${files.length} ${plural(files.length, "file chosen", "files chosen")}`, `${files.length} ${plural(files.length, "fichier choisi", "fichiers choisis")}`) +
      (unknown ? t(`; ${unknown} without a role: choose it, or "Do not send it"`, ` ; ${unknown} sans rôle : choisissez-le, ou « Ne pas l'envoyer »`) : "") +
      (doubles ? t(`; ${doubles} ${plural(doubles, "slot", "slots")} taken twice: keep one file`, ` ; ${doubles} ${plural(doubles, "emplacement", "emplacements")} en double : gardez-en un`) : "") + ".";
    const ul = el("ul", "at-sent-list");
    ul.setAttribute("role", "list");
    files.forEach((file, i) => {
      const role = roles[i] || "";
      const auto = known(file);
      const sl = bySlot[role];
      const double = Boolean(sl && per[role].length > 1);
      const li = el("li", "at-sent-item " + (role === "-" ? "is-skip" : !sl ? "is-unknown" : double ? "is-double" : "is-known"));
      const name = el("p", "at-sent-name");
      const dot = file.name.lastIndexOf(".");
      name.append(el("span", "", dot > 0 ? file.name.slice(0, dot) : file.name), dot > 0 ? file.name.slice(dot) : "");
      name.title = file.name;
      let says;
      if (role === "-") says = t("Not sent.", "Ne part pas.");
      else if (!sl) says = t("Name not recognised: choose its role.", "Nom non reconnu : choisissez son rôle.");
      else if (double) says = t(`Two files for "${sl.label}": keep one.`, `Deux fichiers pour « ${sl.label} » : gardez-en un.`);
      else says = role === auto ? t(`Recognised by its name: ${sl.label}, renamed ${sl.target}.`, `Reconnu à son nom : ${sl.label}, renommé ${sl.target}.`) :
        t(`Role chosen: ${sl.label}, renamed ${sl.target}.`, `Rôle choisi : ${sl.label}, renommé ${sl.target}.`);
      const tooBig = file.size > 8 * 1048576 ? t(" Over 8 MiB: it will be rejected.", " Plus de 8 Mio : il sera refusé.") : "";
      const said = el("p", "at-sent-note", `${says} ${size(file.size)}.${tooBig}`);
      said.id = "role-" + i + "-note";
      const wrap = el("div", "at-sent-role field");
      const label = el("label", "visually-hidden", t(`Role of ${file.name}`, `Rôle de ${file.name}`));
      label.htmlFor = "role-" + i;
      const select = el("select", "select");
      select.id = "role-" + i;
      select.name = "role_" + i;
      select.append(new Option(t("— Choose a role —", "— Rôle à choisir —"), ""));
      for (const s of slots) select.append(new Option(s.label, s.name));
      select.append(new Option(t("Do not send it", "Ne pas l'envoyer"), "-"));
      select.value = role;
      select.setAttribute("aria-describedby", said.id);
      if ((!sl && role !== "-") || double) select.setAttribute("aria-invalid", "true");
      select.addEventListener("change", () => { roles[i] = select.value; render(i); });
      const hidden = el("input");
      hidden.type = "hidden";
      hidden.name = "role_" + i + "_name";
      hidden.value = file.name;
      wrap.append(label, select, hidden);
      li.append(name, said, wrap);
      ul.append(li);
      if (sl && !$(".at-slot-incoming", sl.li)) {
        sl.li.classList.toggle("is-incoming", true);
        const main = $(".at-slot-main", sl.li);
        if (main) main.append(el("p", "at-slot-incoming", t(`Will receive ${file.name} (upload zone).`, `Recevra ${file.name} (zone de dépôt).`)));
      }
    });
    if (summary === status) list.append(ul);
    else list.append(summary, ul);
    count();
    if (focus != null) { const f = $("#role-" + focus, list); if (f) f.focus(); }
  }

  input.addEventListener("change", () => { roles = Array.from(input.files || []).map(known); render(); });
  form.addEventListener("change", (ev) => { if (ev.target.matches("input[type=file]:is([name^=file_],[name^=images_])")) count(); });
  const hasFiles = (ev) => Array.from((ev.dataTransfer && ev.dataTransfer.types) || []).includes("Files");
  zone.addEventListener("dragover", (ev) => {
    if (!hasFiles(ev)) return;
    ev.preventDefault();
    ev.dataTransfer.dropEffect = "copy";
    zone.classList.add("is-over");
  });
  zone.addEventListener("dragleave", (ev) => { if (!zone.contains(ev.relatedTarget)) zone.classList.toggle("is-over", false); });
  zone.addEventListener("drop", (ev) => {
    if (!hasFiles(ev)) return;
    ev.preventDefault();
    zone.classList.toggle("is-over", false);
    try { input.files = ev.dataTransfer.files; } catch { return; }
    input.dispatchEvent(new Event("change", { bubbles: true }));
  });
  // A file dropped next to the zone does not open the image in place of the page (and of the form).
  // A file field, though, takes what is dropped on it (the frames of the import, batch UN4).
  for (const type of ["dragover", "drop"]) document.addEventListener(type, (ev) => { if (hasFiles(ev) && !zone.contains(ev.target) && ev.target.type != "file") ev.preventDefault(); });
  // A file without a role, or two for one slot: say so before sending.
  form.addEventListener("submit", (ev) => {
    const files = Array.from(input.files || []);
    const per = {};
    roles.forEach((r) => { if (r && r !== "-") per[r] = (per[r] || 0) + 1; });
    const bad = files.findIndex((_, i) => !roles[i] || (roles[i] !== "-" && per[roles[i]] > 1));
    if (bad < 0) return;
    ev.preventDefault();
    render(bad);
  });
}

// ---- Workshop: a folded group that opens when a field takes a value (batch UN1) ---------------
// data-fold-when="field=value": the texts and the numbers of a skill switched to "copy".
function foldFollow() {
  for (const d of $$("details[data-fold-when]")) {
    const [name, value] = d.dataset.foldWhen.split("=");
    const form = d.closest("form");
    const field = form && form.elements.namedItem(name);
    if (field && field.addEventListener) field.addEventListener("change", () => { if (field.value === value) d.open = true; });
  }
}

// ---- Workshop: framing a unit (batch UN2) ------------------------------------------------
// The portrait square and the squad strip (data-crop-box) are dragged over the artwork, their
// handle changes the size; with the keyboard, arrows (Shift: 10) and + or −, Enter or Space
// switching the arrows from moving to sizing (toggle button, aria-pressed). The fields (x, y,
// height: data-crop-in) go with the form; the server previews follow the square. A page can have
// two editors (lots AA4 and AA5: the alternate artwork's square), each in its own section.
function crops() {
  for (const root of $$("[data-crop]")) crop(root);
}
function crop(root) {
  const svg = $("svg", root), sec = root.closest("section"), form = root.closest("form"), d = root.dataset;
  const W = +d.w, H = +d.h, P = +d.pad, status = $("[data-crop-status]", sec), el = form && form.elements.namedItem("element");
  const set = (e, a) => { for (const k in a) e.setAttribute(k, a[k]); };
  let timer, said;
  const help = $("[data-crop-help]", sec);
  const boxes = $$("[data-crop-box]", svg).map((g) => ({ g, k: g.dataset.cropBox, r: g.firstElementChild, grip: g.lastElementChild,
    ratio: parseFloat(g.dataset.ratio.replace(",", ".")), f: ["x", "y", "h"].map((p) => $(`[data-crop-in="${g.dataset.cropBox}:${p}"]`, sec)) }));
  const val = (b) => b.f.map((i) => parseInt(i && i.value, 10));
  const unit = () => 1 / ((svg.getScreenCTM() || { a: 1 }).a || 1);
  function draw(b) {
    const [x, y, h] = val(b);
    if ([x, y, h].some(isNaN) || h < 1) return;
    const w = Math.round(h * b.ratio), g = 24 * unit();
    set(b.r, { x, y, width: w, height: h });
    set(b.grip, { x: x + w - g / 2, y: y + h - g / 2, width: g, height: g });
    if (b.k == "square") $("[data-crop-dim]", svg)?.setAttribute("d", `M${-P} ${-P}H${W + P}V${H + P}H${-P}ZM${x} ${y}h${w}v${h}h${-w}Z`);
    else { const o = $("[data-crop-width]", sec); if (o) o.value = w; $("[data-crop-strip]", sec)?.setAttribute("viewBox", `${x} ${y} ${w} ${h}`); }
  }
  // The portrait and the thumbnail of the square being tried, made by the server (nothing is saved).
  function preview() {
    clearTimeout(timer);
    timer = setTimeout(() => {
      const b = boxes.find((x) => x.k == "square"), v = b && val(b);
      if (!v || v.some(isNaN)) return;
      for (const img of $$("[data-crop-img]", sec))
        img.src = d.cropSrc + img.dataset.cropImg + "?square=" + v.join(",") + (el && el.value ? "&element=" + el.value : "");
    }, 250);
  }
  function put(b, x, y, h) {
    h = Math.max(8, Math.min(Math.round(h), 2 * Math.max(W, H)));
    const w = h * b.ratio;
    [Math.max(-w / 2, Math.min(x, W - w / 2)), Math.max(-h / 2, Math.min(y, H - h / 2)), h].forEach((n, i) => { b.f[i].value = Math.round(n); });
    draw(b);
    if (b.k == "square") preview();
  }
  function say(b) {
    clearTimeout(said);
    said = setTimeout(() => {
      const [x, y, h] = val(b);
      if (status) status.textContent = b.k == "square" ? t(`${b.g.dataset.label}: x ${x}, y ${y}, side ${h}.`, `${b.g.dataset.label} : x ${x}, y ${y}, côté ${h}.`) :
        t(`${b.g.dataset.label}: x ${x}, y ${y}, height ${h}.`, `${b.g.dataset.label} : x ${x}, y ${y}, hauteur ${h}.`);
    }, 400);
  }
  for (const b of boxes) {
    if (b.f.some((i) => !i)) continue;
    set(b.g, { role: "button", tabindex: "0", "aria-pressed": "false", "aria-label": b.g.dataset.aria, "aria-describedby": help.id });
    b.g.addEventListener("pointerdown", (e) => {
      if (e.button) return;
      e.preventDefault();
      b.g.focus();
      const [x, y, h] = val(b), u = unit(), sx = e.clientX, sy = e.clientY, size = e.target == b.grip;
      b.move = (ev) => {
        const dx = (ev.clientX - sx) * u, dy = (ev.clientY - sy) * u;
        if (size) put(b, x, y, h + Math.max(dx / b.ratio, dy));
        else put(b, x + dx, y + dy, h);
      };
      b.g.setPointerCapture(e.pointerId);
      b.g.classList.add("is-dragging");
    });
    b.g.addEventListener("pointermove", (e) => { if (b.g.hasPointerCapture(e.pointerId)) b.move(e); });
    b.g.addEventListener("lostpointercapture", () => { b.g.classList.remove("is-dragging"); say(b); });
    b.g.addEventListener("keydown", (e) => {
      if (e.key == "Enter" || e.key == " ") {
        e.preventDefault();
        b.size = !b.size;
        b.g.setAttribute("aria-pressed", b.size);
        b.g.classList.toggle("is-sizing", b.size);
        if (status) status.textContent = b.size ? t(`${b.g.dataset.label}: the arrows change the size.`, `${b.g.dataset.label} : les flèches changent la taille.`) :
          t(`${b.g.dataset.label}: the arrows move.`, `${b.g.dataset.label} : les flèches déplacent.`);
        return;
      }
      const s = e.shiftKey ? 10 : 1, [x, y, h] = val(b);
      const m = (b.size ? { ArrowLeft: [0, 0, -s], ArrowDown: [0, 0, -s], ArrowRight: [0, 0, s], ArrowUp: [0, 0, s] } : { ArrowLeft: [-s, 0, 0], ArrowRight: [s, 0, 0], ArrowUp: [0, -s, 0], ArrowDown: [0, s, 0] })[e.key] ||
        { "+": [0, 0, s], "=": [0, 0, s], "-": [0, 0, -s] }[e.key];
      if (!m) return;
      e.preventDefault();
      put(b, x + m[0] - m[2] * b.ratio / 2, y + m[1] - m[2] / 2, h + m[2]); // the size around the centre
      say(b);
    });
    for (const i of b.f) i.addEventListener("input", () => { draw(b); if (b.k == "square") preview(); });
  }
  el?.addEventListener("change", preview);
  help.hidden = false;
  root.classList.add("is-live");
  new ResizeObserver(() => boxes.forEach(draw)).observe(svg);
}

// ---- Workshop: the anchor of an imported animation (batch UN4) ----------------------------------
// A click in the preview sets the anchor (the ground point under the unit); the cross and the ground
// follow the x and y fields (data-anchor-in), which go with the form. Without script, the fields alone.
function anchors() {
  for (const box of $$("[data-anchor]")) {
    const svg = $("svg", box), [fx, fy] = ["x", "y"].map((k) => $(`[data-anchor-in=${k}]`, box));
    if (!svg || !fx || !fy || fx.readOnly) continue;
    const mark = $("[data-anchor-mark]", svg), ground = $("[data-anchor-ground]", svg), a = +svg.dataset.arm;
    const draw = () => {
      const x = parseInt(fx.value, 10), y = parseInt(fy.value, 10);
      if (isNaN(x) || isNaN(y)) return;
      mark.setAttribute("d", `M${x - a} ${y}h${2 * a}M${x} ${y - a}v${2 * a}`);
      ground.setAttribute("y1", y);
      ground.setAttribute("y2", y);
    };
    fx.addEventListener("input", draw);
    fy.addEventListener("input", draw);
    svg.addEventListener("click", (e) => {
      const p = new DOMPoint(e.clientX, e.clientY).matrixTransform(svg.getScreenCTM().inverse());
      fx.value = Math.round(p.x);
      fy.value = Math.round(p.y);
      draw();
    });
    svg.classList.add("is-live");
  }
}

// Batch UN5: the preview of a sprite (data-sprite-img) requested again with its sprite_* settings.
function spriteLive() {
  for (const box of $$("[data-sprite]")) box.addEventListener("change", (ev) => {
    if (ev.target.type == "file") return;
    const q = new URLSearchParams();
    for (const i of $$(`input[name^=${box.dataset.sprite || "sprite_"}]`, box)) if (i.type != "file" && (!/radio|checkbox/.test(i.type) || i.checked)) q.append(i.name, i.value);
    for (const img of $$("[data-sprite-img]", box)) {
      img.classList.add("is-loading");
      img.onload = img.onerror = () => img.classList.remove("is-loading");
      img.src = img.dataset.spriteImg + "?" + q;
    }
  });
}
