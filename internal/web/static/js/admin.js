// Admin: comfort only. Every page works without JavaScript (plain forms, POST then
// redirect); this module adds confirmation through a <dialog>, sorting and filtering of
// small lists, local time, countdowns, copying, the JSON editor, the entity picker,
// showing passwords; and since batch 133: the picker in a window for every id field
// (data-pick, data-pick-from) with the preview of the designated entity, the editor of
// reward lists (data-rewards), the command palette (Ctrl+K or "/") and search as you type;
// batch 135: the same picker for image fields (data-pick="images:<folder>").
// Batch UN1: bulk upload of the workshop files (data-bulk) and its folded groups.
// Batch UN2: framing a workshop unit (data-crop: drag, keyboard, previews).
// Batch UN4: the anchor of an animation imported frame by frame (data-anchor: a click sets it).
// Content policy: script-src 'self', no inline handler.

// The language of the page: every text the script shows exists in English and in French.
const fr = document.documentElement.lang === "fr";
const t = (en, french) => (fr ? french : en);
const locale = fr ? "fr-FR" : "en-GB";
const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));
const pad = (n) => String(n).padStart(2, "0");
const debounce = (fn, ms) => { let t; return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); }; };
// Admin URLs, under its optional prefix (BF_WEB_ADMIN_PREFIX).
const BASE = (document.body.dataset.base || "/").replace(/\/?$/, "/");
const adminURL = (p) => BASE + String(p).replace(/^\//, "");
const fold = (s) => String(s).normalize("NFD").replace(/[̀-ͯ]/g, "").toLowerCase();
const svg = (inner) => `<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">${inner}</svg>`;
const ICON = {
  grid: '<rect width="7" height="7" x="3" y="3" rx="1"/><rect width="7" height="7" x="14" y="3" rx="1"/><rect width="7" height="7" x="14" y="14" rx="1"/><rect width="7" height="7" x="3" y="14" rx="1"/>',
  search: '<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/>',
  x: '<path d="M18 6 6 18"/><path d="m6 6 12 12"/>',
  alert: '<circle cx="12" cy="12" r="10"/><path d="M12 8v4"/><path d="M12 16h.01"/>',
  plus: '<path d="M5 12h14"/><path d="M12 5v14"/>',
  trash: '<path d="M3 6h18"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/><path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/>',
  page: '<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/>',
  enter: '<path d="M9 10 4 15l5 5"/><path d="M20 4v7a4 4 0 0 1-4 4H4"/>',
};

// ---- Local time next to the server time ---------------------------------------------
function localTimes(root = document) {
  for (const el of $$("time[data-local]", root)) {
    if (el.dataset.localDone) continue;
    const d = new Date(el.getAttribute("datetime"));
    if (Number.isNaN(d.getTime())) continue;
    el.dataset.localDone = "1";
    // data-offset: how far ahead of UTC the displayed (server) time is, in seconds; a
    // browser at the same offset already reads it as its own time.
    if (d.getTimezoneOffset() * -60 === +(el.dataset.offset || 0)) continue;
    const span = document.createElement("span");
    span.className = "local subtle";
    const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`;
    const day = d.toLocaleDateString(locale, { day: "numeric", month: "short" });
    const inTable = el.closest("td, th") !== null;
    span.textContent = inTable ? t(`${day} ${hm} (local)`, `${day} ${hm} (locale)`) :
      t(` (${day} ${hm} your time)`, ` (${day} ${hm}, heure locale)`);
    el.after(span);
  }
}

// ---- Countdowns (updated every minute) -------------------------------------------------
function countdowns() {
  const els = $$("[data-countdown]");
  if (!els.length) return;
  const tick = () => {
    const now = Date.now();
    for (const el of els) {
      const end = Date.parse(el.dataset.countdown);
      if (Number.isNaN(end)) continue;
      let s = Math.max(0, Math.round((end - now) / 1000));
      const d = Math.floor(s / 86400); s -= d * 86400;
      const h = Math.floor(s / 3600); s -= h * 3600;
      const m = Math.floor(s / 60);
      const parts = t([d && `${d}d`, (d || h) && `${h}h`, `${m}m`], [d && `${d} j`, (d || h) && `${h} h`, `${m} min`]);
      el.textContent = parts.filter(Boolean).join(" ");
    }
  };
  tick();
  setInterval(tick, 60_000);
}

// ---- Confirmation through a <dialog> ---------------------------------------------------
let confirmDialog;
function getConfirmDialog() {
  if (confirmDialog) return confirmDialog;
  confirmDialog = document.createElement("dialog");
  confirmDialog.className = "dialog";
  confirmDialog.setAttribute("aria-labelledby", "confirm-title");
  confirmDialog.innerHTML = `<form method="dialog">
    <div class="dialog-body"><h2 id="confirm-title"></h2><p id="confirm-text"></p>
    <div class="field" id="confirm-typed" hidden><label for="confirm-input"></label>
    <input class="input" id="confirm-input" autocomplete="off" spellcheck="false"></div></div>
    <div class="dialog-actions"><button class="btn btn-ghost" value="cancel" autofocus>${t("Cancel", "Annuler")}</button>
    <button class="btn btn-red" value="ok" id="confirm-ok"></button></div></form>`;
  document.body.append(confirmDialog);
  return confirmDialog;
}

function confirmForms() {
  document.addEventListener("submit", (ev) => {
    const form = ev.target;
    if (!(form instanceof HTMLFormElement) || !form.dataset.confirm || form.dataset.confirmed === "1") return;
    ev.preventDefault();
    const dlg = getConfirmDialog();
    $("#confirm-title", dlg).textContent = form.dataset.confirmTitle || t("Confirm", "Confirmer");
    $("#confirm-text", dlg).textContent = form.dataset.confirm;
    const ok = $("#confirm-ok", dlg);
    ok.textContent = form.dataset.confirmOk || t("Confirm", "Confirmer");
    ok.className = form.dataset.confirmDanger === "false" ? "btn btn-blue" : "btn btn-red";
    const typed = $("#confirm-typed", dlg);
    const input = $("#confirm-input", dlg);
    const expected = form.dataset.confirmType || "";
    typed.hidden = !expected;
    input.value = "";
    if (expected) {
      $("label", typed).textContent = t(`Type "${expected}" to confirm`, `Tapez « ${expected} » pour confirmer`);
      ok.disabled = true;
      input.oninput = () => { ok.disabled = input.value.trim() !== expected; };
    } else {
      ok.disabled = false;
    }
    const submitter = ev.submitter;
    dlg.returnValue = "";
    dlg.addEventListener("close", function onClose() {
      dlg.removeEventListener("close", onClose);
      if (dlg.returnValue === "ok") {
        form.dataset.confirmed = "1";
        form.requestSubmit(submitter && submitter.form === form ? submitter : undefined);
      }
      dlg.returnValue = "";
    });
    dlg.showModal();
    if (expected) input.focus();
  });
}

// ---- Buttons busy while sending (no double submission) ---------------------------------
function busyButtons() {
  document.addEventListener("submit", (ev) => {
    if (ev.defaultPrevented) return;
    const btn = ev.submitter;
    if (btn && btn.matches("button")) {
      setTimeout(() => { btn.setAttribute("aria-busy", "true"); btn.disabled = true; }, 0);
    }
  });
  // Going back (back/forward cache): the buttons become usable again.
  window.addEventListener("pageshow", (ev) => {
    if (!ev.persisted) return;
    for (const b of $$("button[aria-busy=true]")) { b.disabled = false; b.setAttribute("aria-busy", "false"); }
  });
}

// ---- Passwords: show or hide -------------------------------------------------------------
function passwordToggles() {
  for (const btn of $$("[data-toggle-password]")) {
    const input = document.getElementById(btn.dataset.togglePassword);
    if (!input) continue;
    btn.hidden = false;
    btn.setAttribute("aria-pressed", "false");
    btn.addEventListener("click", () => {
      const show = input.type === "password";
      input.type = show ? "text" : "password";
      btn.setAttribute("aria-pressed", String(show));
      btn.querySelector(".label").textContent = show ? t("Hide", "Masquer") : t("Show", "Afficher");
    });
  }
}

// ---- Copy to the clipboard ---------------------------------------------------------------
function copyButtons(root = document) {
  for (const btn of $$("[data-copy]", root)) {
    if (btn.dataset.copyReady) continue;
    btn.dataset.copyReady = "1";
    btn.hidden = false;
    btn.addEventListener("click", async () => {
      const src = document.querySelector(btn.dataset.copy);
      const text = src ? (src.value ?? src.textContent).trim() : "";
      try {
        await navigator.clipboard.writeText(text);
        toast(t("Copied.", "Copié dans le presse-papiers."));
      } catch {
        toast(t("Copy failed: select the text.", "Copie impossible : sélectionnez le texte."), true);
      }
    });
  }
}

// ---- Toasts ---------------------------------------------------------------------------------
function toast(text, error = false) {
  let box = $(".toasts");
  if (!box) {
    box = document.createElement("div");
    box.className = "toasts";
    box.setAttribute("aria-live", "polite");
    document.body.append(box);
  }
  const t = document.createElement("div");
  t.className = error ? "toast toast-err" : "toast";
  t.setAttribute("role", error ? "alert" : "status");
  t.textContent = text;
  box.append(t);
  if (!error) setTimeout(() => t.remove(), 5000);
}

function toasts() {
  for (const t of $$(".toast[data-autodismiss]")) setTimeout(() => { t.hidden = true; }, 5000);
  document.addEventListener("click", (ev) => {
    const close = ev.target.closest("[data-dismiss]");
    if (close) close.closest(".toast, .alert")?.setAttribute("hidden", "");
  });
}

// ---- Tables: sort and filter ------------------------------------------------------------
function sortableTables(root = document) {
  for (const table of $$("table[data-sortable]", root)) {
    if (table.dataset.sortReady) continue;
    table.dataset.sortReady = "1";
    const ths = $$("thead th[data-sort]", table);
    ths.forEach((th) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "sort";
      btn.innerHTML = th.innerHTML +
        '<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m21 16-4 4-4-4"/><path d="M17 20V4"/><path d="m3 8 4-4 4 4"/><path d="M7 4v16"/></svg>';
      th.textContent = "";
      th.append(btn);
      btn.addEventListener("click", () => {
        const dir = th.getAttribute("aria-sort") === "ascending" ? "descending" : "ascending";
        ths.forEach((o) => o.removeAttribute("aria-sort"));
        th.setAttribute("aria-sort", dir);
        const idx = Array.from(th.parentNode.children).indexOf(th);
        const kind = th.dataset.sort;
        const body = table.tBodies[0];
        const key = (tr) => {
          const cell = tr.children[idx];
          const raw = cell ? (cell.dataset.value ?? cell.textContent.trim()) : "";
          if (kind === "num") return parseFloat(raw.replace(/[^\d.,-]/g, "").replace(",", ".")) || 0;
          return raw.toLocaleLowerCase();
        };
        const rows = Array.from(body.rows).sort((a, b) => {
          const x = key(a), y = key(b);
          const c = typeof x === "number" ? x - y : String(x).localeCompare(String(y), t("en", "fr"));
          return dir === "ascending" ? c : -c;
        });
        body.append(...rows);
      });
    });
  }
  for (const input of $$("input[data-filter]", root)) {
    const table = document.querySelector(input.dataset.filter);
    if (!table || input.dataset.filterReady) continue;
    input.dataset.filterReady = "1";
    input.closest("[hidden]")?.removeAttribute("hidden");
    input.addEventListener("input", () => {
      const q = input.value.trim().toLocaleLowerCase();
      for (const tr of table.tBodies[0].rows) tr.hidden = q !== "" && !tr.textContent.toLocaleLowerCase().includes(q);
    });
  }
}

// ---- JSON editor: Tab, Escape, validation --------------------------------------------
function jsonEditors() {
  for (const ta of $$("textarea[data-json]")) {
    ta.addEventListener("keydown", (ev) => {
      if (ev.key === "Tab" && !ev.shiftKey && !ev.altKey && !ev.ctrlKey && !ev.metaKey && ta.dataset.tabTrap !== "off") {
        ev.preventDefault();
        ta.setRangeText("  ", ta.selectionStart, ta.selectionEnd, "end");
      } else if (ev.key === "Escape") {
        ta.dataset.tabTrap = "off";
        ta.blur();
      }
    });
    ta.addEventListener("focus", () => { ta.dataset.tabTrap = "on"; });
    // Tab inserts two spaces: the keyboard way out (Escape) is told next to the field.
    const described = (ta.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean);
    if (!described.some((id) => /Échap|Escape/.test(document.getElementById(id)?.textContent || ""))) {
      const hint = document.createElement("p");
      hint.className = "hint";
      hint.id = ta.id + "-keyboard";
      hint.textContent = t("Tab inserts two spaces; Escape returns focus to the page.", "Tabulation : deux espaces ; Échap rend le focus à la page.");
      ta.after(hint);
      ta.setAttribute("aria-describedby", described.concat(hint.id).join(" "));
    }
    const status = document.getElementById(ta.dataset.json);
    const validate = document.querySelector(`[data-json-validate="${ta.id}"]`);
    validate?.removeAttribute("hidden");
    validate?.addEventListener("click", () => {
      try {
        JSON.parse(ta.value);
        if (status) { status.textContent = t("Valid JSON.", "JSON valide."); status.className = "json-status field-error ok"; }
        ta.removeAttribute("aria-invalid");
      } catch (e) {
        const m = /position (\d+)/.exec(e.message);
        let where = "";
        if (m) {
          const pos = Number(m[1]);
          const before = ta.value.slice(0, pos).split("\n");
          where = t(` (line ${before.length}, column ${before.at(-1).length + 1})`, ` (ligne ${before.length}, colonne ${before.at(-1).length + 1})`);
        }
        if (status) { status.textContent = t("Invalid JSON", "JSON invalide") + where + t(": ", " : ") + e.message; status.className = "json-status field-error"; }
        ta.setAttribute("aria-invalid", "true");
      }
    });
  }
}

// ---- Entity picker (ARIA combobox) ----------------------------------------------------------
function pickers() {
  for (const box of $$("[data-picker]")) {
    const input = $("input[role=combobox]", box);
    const list = $("[role=listbox]", box);
    const hidden = $("input[type=hidden]", box);
    if (!input || !list) continue;
    let timer, active = -1;
    const options = () => $$("[role=option]", list);
    const setActive = (i) => {
      const opts = options();
      opts.forEach((o, j) => o.setAttribute("aria-selected", String(j === i)));
      active = i;
      if (opts[i]) input.setAttribute("aria-activedescendant", opts[i].id);
      else input.removeAttribute("aria-activedescendant");
    };
    const choose = (opt) => {
      if (!opt) return;
      input.value = opt.dataset.label;
      if (hidden) hidden.value = opt.dataset.value;
      list.hidden = true;
      input.setAttribute("aria-expanded", "false");
      input.dispatchEvent(new CustomEvent("picker-chosen", { detail: { id: opt.dataset.value, label: opt.dataset.label, thumb: opt.dataset.thumb } }));
    };
    input.addEventListener("input", () => {
      // The text changes: the id chosen before no longer holds (the server would read the text).
      if (hidden) hidden.value = "";
      clearTimeout(timer);
      const q = input.value.trim();
      if (q.length < 2) { list.hidden = true; input.setAttribute("aria-expanded", "false"); return; }
      timer = setTimeout(async () => {
        try {
          const res = await fetch(`${box.dataset.picker}?q=${encodeURIComponent(q)}`, { headers: { Accept: "application/json" } });
          const items = res.ok ? await res.json() : [];
          list.replaceChildren(...items.slice(0, 20).map((it, i) => {
            const li = document.createElement("li");
            li.id = `${list.id}-opt-${i}`;
            li.className = "picker-option";
            li.setAttribute("role", "option");
            li.dataset.value = it.id;
            li.dataset.label = it.label;
            if (it.thumb) {
              // Thumbnail of the content, given only if the file exists (batch W2).
              li.dataset.thumb = it.thumb;
              const box = document.createElement("span");
              box.className = "card-thumb";
              const img = document.createElement("img");
              img.src = adminURL(it.thumb);
              img.alt = "";
              img.width = 36;
              img.height = 36;
              box.append(img);
              li.append(box);
            }
            const name = document.createElement("span");
            name.textContent = it.label;
            li.append(name);
            if (it.sub) { const s = document.createElement("small"); s.textContent = it.sub; li.append(s); }
            li.addEventListener("mousedown", (e) => { e.preventDefault(); choose(li); });
            return li;
          }));
          list.hidden = items.length === 0;
          input.setAttribute("aria-expanded", String(items.length > 0));
          setActive(-1);
        } catch { list.hidden = true; }
      }, 200);
    });
    input.addEventListener("keydown", (ev) => {
      const opts = options();
      if (ev.key === "ArrowDown" && opts.length) { ev.preventDefault(); setActive(Math.min(active + 1, opts.length - 1)); }
      else if (ev.key === "ArrowUp" && opts.length) { ev.preventDefault(); setActive(Math.max(active - 1, 0)); }
      else if (ev.key === "Enter" && active >= 0) { ev.preventDefault(); choose(opts[active]); }
      else if (ev.key === "Escape") { list.hidden = true; input.setAttribute("aria-expanded", "false"); }
    });
    input.addEventListener("blur", () => setTimeout(() => { list.hidden = true; input.setAttribute("aria-expanded", "false"); }, 150));
  }
}

// ---- Tabs: arrow keys ------------------------------------------------------------------------
function tabs() {
  for (const list of $$("[role=tablist]")) {
    const tabsEls = $$("[role=tab]", list);
    list.addEventListener("keydown", (ev) => {
      const i = tabsEls.indexOf(document.activeElement);
      if (i < 0) return;
      let j = i;
      if (ev.key === "ArrowRight") j = (i + 1) % tabsEls.length;
      else if (ev.key === "ArrowLeft") j = (i - 1 + tabsEls.length) % tabsEls.length;
      else if (ev.key === "Home") j = 0;
      else if (ev.key === "End") j = tabsEls.length - 1;
      else return;
      ev.preventDefault();
      tabsEls[j].focus();
    });
  }
}

// ---- Dialogs: opening without Invoker Commands, refreshing previews ------------------------
function dialogs() {
  const native = "commandForElement" in HTMLButtonElement.prototype;
  for (const btn of $$("button[commandfor]")) {
    if (native) continue;
    btn.addEventListener("click", () => {
      const dlg = document.getElementById(btn.getAttribute("commandfor"));
      const cmd = btn.getAttribute("command");
      if (!(dlg instanceof HTMLDialogElement)) return;
      if (cmd === "show-modal") dlg.showModal();
      else if (cmd === "close") dlg.close();
    });
  }
  for (const btn of $$("[data-refresh-frame]")) {
    btn.hidden = false;
    btn.addEventListener("click", () => {
      const frame = document.querySelector(btn.dataset.refreshFrame);
      if (frame) frame.src = frame.src;
    });
  }
}

// ---- aria-invalid kept in line with :user-invalid ----------------------------------------
function invalidSync() {
  const sync = (ev) => {
    const el = ev.target;
    if (!el.matches?.("input, textarea, select") || el.dataset.serverInvalid) return;
    if (el.matches(":user-invalid")) el.setAttribute("aria-invalid", "true");
    else el.removeAttribute("aria-invalid");
  };
  document.addEventListener("blur", sync, true);
  document.addEventListener("input", (ev) => { if (ev.target.getAttribute?.("aria-invalid") === "true") sync(ev); });
}

// ---- Kinds of the picker (batch 133) --------------------------------------------------------
// [article + name, "among …", filters]. The keys are the kinds of /search/{kind}.
const ELEMENTS = [["fire", t("Fire", "Feu")], ["water", t("Water", "Eau")], ["earth", t("Earth", "Terre")],
  ["thunder", t("Thunder", "Foudre")], ["light", t("Light", "Lumière")], ["dark", t("Dark", "Ténèbres")]];
const VORTEX = [["type", t("Land", "Terre"), [["99", "Vortex"]]]];
const KINDS = {
  units: [t("a unit", "une unité"), t("the units", "les unités"), [["element", t("Element", "Élément"), ELEMENTS],
    ["rarity", t("Rarity", "Rareté"), [1, 2, 3, 4, 5, 6, 7].map((r) => [String(r), r + "★"]).concat([["8", "Omni"]])]]],
  items: [t("an item", "un objet"), t("the items", "les objets"), [["type", "Type", [["1", t("Items", "Objets")], ["2", t("Materials", "Matériaux")],
    ["3", t("Spheres", "Sphères")], ["4", t("Evolution", "Évolution")], ["5", "Boosters"], ["6", t("Crafted spheres", "Sphères forgées")]]]]],
  missions: [t("a mission", "une mission"), t("the missions", "les missions")],
  dungeons: [t("a dungeon", "un donjon"), t("the dungeons", "les donjons"), VORTEX],
  zones: [t("an area", "une zone"), t("the areas", "les zones"), VORTEX],
  gates: [t("a gate", "un portail"), t("the gates", "les portails")],
  players: [t("a player", "un joueur"), t("the players", "les joueurs")],
  tokens: [t("an event token", "un jeton d'événement"), t("the event tokens", "les jetons d'événement")],
  tickets: [t("a V2 summon ticket", "un ticket d'invocation V2"), t("the V2 summon tickets", "les tickets d'invocation V2")],
  selectors: [t("a selector ticket", "un ticket de sélecteur"), t("the selector tickets", "les tickets de sélecteur")],
  keys: [t("a dungeon key", "une clé de donjon"), t("the dungeon keys", "les clés de donjon")],
  medals: [t("a medal", "une médaille"), t("the medals", "les médailles")],
  arms: [t("a Summoner arm", "une arme d'invocateur"), t("the Summoner arms", "les armes d'invocateur")],
  skills: [t("an Elgif skill", "une compétence Elgif"), t("the Elgif skills", "les compétences Elgif")],
  bb: [t("a Brave Burst", "une Brave Burst"), t("the Brave Bursts", "les Brave Burst")],
  leaders: [t("a leader skill", "une compétence de chef"), t("the leader skills", "les compétences de chef")],
  raid_quests: [t("a raid quest", "une quête de raid"), t("the raid quests", "les quêtes de raid")],
  raid_bosses: [t("a raid boss", "un boss de raid"), t("the raid bosses", "les boss de raid")],
  raid_maps: [t("a raid map", "une carte de raid"), t("the raid maps", "les cartes de raid")],
  images: [t("an image", "une image"), t("the images", "les images")],
};
// Value of a type selector → kind (and "type" filter of the items). Vocabularies: gift types
// (admincore.GiftKinds), inventories (Holdings), kinds of the login calendar, codes of the
// Presents box (present_type). "": the type has no id.
const PICK = {
  zel: "", item: "items", material: "items:2", unit: "units", sphere: "items:3", gems: "", dungeon_key: "keys",
  karma: "", medal: "medals", summoner_sp: "", summoner_arm: "arms", summon_ticket: "", summon_ticket_v2: "tickets",
  guild_tokens: "", event_token: "tokens", selector_ticket: "selectors",
  key: "keys", ticket_v2: "tickets", sp: "",
  gem: "", honor: "", ticket: "", selector: "selectors", token: "tokens",
  3: "", 4: "items", 5: "items:2", 6: "units", 7: "items:3", 8: "", 9: "keys", 10: "", 11: "", 12: "medals",
  17: "", 18: "arms", 8000: "", 8001: "tickets", 8002: "", 8004: "tokens", 8005: "selectors",
};
const parseKind = (s) => { const [kind = "", type = ""] = String(s || "").split(":"); return { kind: KINDS[kind] ? kind : "", type }; };
// What narrows a search beyond the kind: the folder of an image, and in the workshop the open
// entry (its pending files, those the workshop has published); for an entity, in a workshop
// form (data-pick-workshop), its entries not yet in service, except the open entry
// (data-pick-workshop-published: the published ones only, the template field).
const scopeOf = (kind, type, input) => {
  if (kind === "images") return { folder: type, workshop: input?.dataset.pickWorkshop };
  const at = input?.dataset.pickWorkshop;
  if (at == null) return {};
  return input.dataset.pickWorkshopPublished != null ? { workshop: at, published: "1" } : { workshop: at };
};
// The mark of a workshop entry (it.workshop: its state, in the language of the request): a pill.
function workshopPill(it) {
  const pill = document.createElement("span");
  pill.className = "pill " + (/^(en attente|waiting)/.test(it.workshop) ? "pill-pending" : "pill-info") + " pick-workshop";
  pill.textContent = t("Workshop: ", "Atelier : ") + it.workshop;
  return pill;
}

async function getJSON(path, params = {}, signal) {
  const u = new URL(adminURL(path), location.href);
  for (const [k, v] of Object.entries(params)) if (v !== "" && v != null) u.searchParams.set(k, v);
  const res = await fetch(u, { headers: { Accept: "application/json" }, signal, credentials: "same-origin" });
  if (!res.ok) throw new Error("HTTP " + res.status);
  return { items: await res.json(), more: res.headers.get("X-Plus") === "1" };
}

// The entity of an id, cached: null if unknown, undefined if the request failed.
const known = new Map();
const keyOf = (kind, scope, id) => kind + ":" + JSON.stringify(scope) + ":" + id;
function lookup(kind, id, scope = {}) {
  const key = keyOf(kind, scope, id);
  if (!known.has(key)) {
    known.set(key, getJSON("search/" + kind, { ...scope, id }).then((r) => r.items[0] || null).catch(() => { known.delete(key); return undefined; }));
  }
  return known.get(key);
}
const remember = (kind, it, scope = {}) => known.set(keyOf(kind, scope, it.id), Promise.resolve(it));

function thumbEl(it, size) {
  const box = document.createElement("span");
  box.className = "card-thumb pick-thumb";
  if (it && it.thumb) {
    const img = new Image(size, size);
    img.alt = "";
    img.loading = "lazy";
    img.decoding = "async";
    img.src = adminURL(it.thumb);
    box.append(img);
  } else box.innerHTML = svg(ICON.grid);
  return box;
}
// The detail line without the trailing id (shown apart).
const subOf = (it) => (it.sub || "").replace(new RegExp(" · " + String(it.id).replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "$"), "");

// A closed window gives the focus back to what had it before (the browser sometimes does it
// late: a key typed right away would go to the hidden field).
function returnFocus(dlg) {
  let opener = null;
  dlg.addEventListener("close", () => {
    const a = document.activeElement;
    if (opener?.isConnected && (!a || a === document.body || dlg.contains(a))) opener.focus();
    opener = null;
  });
  return () => { opener = document.activeElement; };
}

// ---- Picker window: search, filters, browsing, keyboard -------------------------------------
const picker = (() => {
  let dlg, q, list, filters, status, moreBtn, title, sentinel, mark, st = {}, seq = 0;
  const opts = () => $$("[role=option]", list);
  function build() {
    dlg = document.createElement("dialog");
    dlg.className = "dialog pick-dialog";
    dlg.setAttribute("aria-labelledby", "pick-title");
    dlg.setAttribute("closedby", "any");
    dlg.innerHTML = `<div class="pick-head"><h2 id="pick-title"></h2>
      <button type="button" class="btn btn-ghost btn-sm" data-close>${svg(ICON.x)}<span class="visually-hidden">${t("Close", "Fermer")}</span></button></div>
      <div class="pick-search">${svg(ICON.search)}<input class="input" type="search" id="pick-q" autocomplete="off" spellcheck="false"
        placeholder="${t("Name or id…", "Nom ou identifiant…")}" role="combobox" aria-expanded="true" aria-controls="pick-list" aria-autocomplete="list" aria-describedby="pick-status"></div>
      <div class="pick-filters" hidden></div>
      <ul class="pick-grid" id="pick-list" role="listbox" aria-labelledby="pick-title"></ul>
      <div class="pick-foot"><p class="pick-status" id="pick-status" role="status"></p>
      <button type="button" class="btn btn-ghost btn-sm" data-more hidden>${t("More results", "Plus de résultats")}</button>
      <span class="pick-keys">${t("<kbd>↑</kbd><kbd>↓</kbd> browse · <kbd>Enter</kbd> pick · <kbd>Esc</kbd> close",
        "<kbd>↑</kbd><kbd>↓</kbd> parcourir · <kbd>Entrée</kbd> choisir · <kbd>Échap</kbd> fermer")}</span></div>`;
    document.body.append(dlg);
    mark = returnFocus(dlg);
    q = $("#pick-q", dlg); list = $("#pick-list", dlg); filters = $(".pick-filters", dlg);
    status = $("#pick-status", dlg); moreBtn = $("[data-more]", dlg); title = $("#pick-title", dlg);
    $("[data-close]", dlg).addEventListener("click", () => dlg.close());
    dlg.addEventListener("click", (ev) => { if (ev.target === dlg) dlg.close(); });
    q.addEventListener("input", debounce(() => load(true), 180));
    q.addEventListener("keydown", keys);
    moreBtn.addEventListener("click", () => { st.page++; load(false); });
    // Infinite scroll: a sentinel at the end of the list loads the next page.
    sentinel = document.createElement("li");
    sentinel.className = "pick-sentinel";
    sentinel.setAttribute("role", "presentation");
    new IntersectionObserver((e) => { if (e[0].isIntersecting && !moreBtn.hidden && !st.busy) { st.page++; load(false); } },
      { root: list, rootMargin: "120px" }).observe(sentinel);
    list.addEventListener("click", (ev) => { const li = ev.target.closest("[role=option]"); if (li) choose(li); });
  }
  function setActive(i) {
    const o = opts();
    if (!o.length) { st.active = -1; q.removeAttribute("aria-activedescendant"); return; }
    i = Math.max(0, Math.min(i, o.length - 1));
    o.forEach((el, j) => el.setAttribute("aria-selected", String(j === i)));
    st.active = i;
    q.setAttribute("aria-activedescendant", o[i].id);
    o[i].scrollIntoView({ block: "nearest" });
  }
  function cols() {
    const o = opts();
    if (!o.length) return 1;
    const top = o[0].offsetTop;
    return Math.max(1, o.filter((el) => el.offsetTop === top).length);
  }
  function keys(ev) {
    // Escape closes, even when the search field has text (the browser would clear it).
    if (ev.key === "Escape") { ev.preventDefault(); dlg.close(); return; }
    const n = opts().length;
    if (!n) return;
    const a = st.active;
    let j = null;
    if (ev.key === "ArrowDown") j = a < 0 ? 0 : a + cols();
    else if (ev.key === "ArrowUp") j = a < 0 ? 0 : a - cols();
    else if (ev.key === "ArrowRight" && a >= 0) j = a + 1;
    else if (ev.key === "ArrowLeft" && a >= 0) j = a - 1;
    else if (ev.key === "PageDown") j = Math.max(a, 0) + cols() * 3;
    else if (ev.key === "Enter") { ev.preventDefault(); choose(opts()[Math.max(a, 0)]); return; }
    if (j === null) return;
    ev.preventDefault();
    if (j >= n && !moreBtn.hidden && !st.busy) { st.page++; load(false); }
    setActive(j);
  }
  function option(it) {
    const li = document.createElement("li");
    li.id = "pick-opt-" + seq++;
    li.className = "pick-card" + (it.id === st.current ? " is-current" : "");
    li.setAttribute("role", "option");
    li.setAttribute("aria-selected", "false");
    li._item = it;
    const name = document.createElement("span");
    name.className = "pick-name";
    name.textContent = it.label;
    const id = document.createElement("span");
    id.className = "pick-id mono";
    id.textContent = it.id;
    const sub = document.createElement("small");
    sub.className = "pick-sub";
    sub.textContent = subOf(it);
    li.append(thumbEl(it, 56), name, ...(it.workshop ? [workshopPill(it)] : []), sub, id);
    return li;
  }
  async function load(reset) {
    if (reset) { st.page = 1; st.count = 0; }
    const ctl = (st.ctl?.abort(), st.ctl = new AbortController());
    st.busy = true;
    status.textContent = t("Searching…", "Recherche…");
    try {
      const term = q.value.trim();
      const { items, more } = await getJSON("search/" + st.kind, { q: term, page: st.page, limit: 48, ...st.filters }, ctl.signal);
      if (reset) list.replaceChildren(sentinel);
      for (const it of items) { remember(st.kind, it, st.scope); sentinel.before(option(it)); }
      st.count += items.length;
      moreBtn.hidden = !more;
      const n = `${st.count}${more ? "+" : ""}`;
      status.textContent = st.count ? (term ? t(`${n} result(s).`, `${n} résultat(s).`) :
        t(`${n} result(s): browse, or type to search.`, `${n} résultat(s) : parcourez, ou tapez pour chercher.`)) :
        (term ? t(`No result for "${term}".`, `Aucun résultat pour « ${term} ».`) : t("No entry.", "Aucune entrée."));
      if (reset) setActive(term ? 0 : opts().findIndex((o) => o._item.id === st.current));
    } catch (e) {
      if (e.name !== "AbortError") status.textContent = t("The search failed; try again.", "La recherche a échoué ; réessayez.");
    } finally {
      if (ctl === st.ctl) st.busy = false;
    }
  }
  function renderFilters() {
    const groups = KINDS[st.kind][2] || [];
    filters.hidden = !groups.length;
    filters.replaceChildren(...groups.map(([name, label, values]) => {
      const g = document.createElement("div");
      g.className = "pick-filter";
      g.setAttribute("role", "group");
      g.setAttribute("aria-label", label);
      for (const [v, text] of values) {
        const b = document.createElement("button");
        b.type = "button";
        b.className = "chip" + (name === "element" ? " chip-" + v : "");
        b.textContent = text;
        b.setAttribute("aria-pressed", String(st.filters[name] === v));
        b.addEventListener("click", () => {
          const on = st.filters[name] !== v;
          if (on) st.filters[name] = v; else delete st.filters[name];
          $$("button", g).forEach((o) => o.setAttribute("aria-pressed", String(o === b && on)));
          q.focus();
          load(true);
        });
        g.append(b);
      }
      return g;
    }));
  }
  function choose(li) {
    if (!li) return;
    const done = st.onPick;
    st.onPick = null;
    dlg.close();
    done?.(li._item);
  }
  return {
    open(kind, { current = "", type = "", scope = {}, onPick } = {}) {
      if (!KINDS[kind]) return;
      if (!dlg) build();
      const img = kind === "images";
      st = { kind, page: 1, count: 0, active: -1, scope, filters: { ...scope, ...(type && !img ? { type } : {}) }, current: String(current), onPick };
      title.textContent = t("Pick ", "Choisir ") + KINDS[kind][0] + (img ? t(` from content/${type}/`, ` de content/${type}/`) : "");
      dlg.classList.toggle("pick-images", img);
      q.placeholder = img ? t("File name…", "Nom du fichier…") : t("Name or id…", "Nom ou identifiant…");
      q.value = "";
      list.replaceChildren(sentinel);
      renderFilters();
      mark();
      dlg.showModal();
      q.focus();
      load(true);
    },
  };
})();

// ---- Id fields: picker button and preview of the entity ----------------------------------------
function renderChip(chip, it, kind, id, type, scope = {}) {
  if (it === undefined || !id) { chip.hidden = true; chip.replaceChildren(); return; }
  chip.hidden = false;
  const img = kind === "images";
  if (!it) {
    chip.className = "pick-chip pick-chip-err";
    chip.innerHTML = svg(ICON.alert);
    // In a workshop form, the id is not one of its entries not yet in service either.
    const where = img || scope.workshop == null ? t(" of the game", " du jeu") :
      scope.published ? t(" of the game nor among the published entries of the workshop", " du jeu ni parmi les contenus publiés de l'atelier") :
        t(" of the game nor of the workshop", " du jeu ni de l'atelier");
    chip.append(img ? t(`"${id}" is not an image of content/${type}/: the file does not exist.`, `« ${id} » n'est pas une image de content/${type}/ : le fichier n'existe pas.`) :
      t(`"${id}" matches nothing among ${KINDS[kind][1]}${where}.`, `« ${id} » ne désigne rien parmi ${KINDS[kind][1]}${where}.`));
    return;
  }
  chip.className = "pick-chip" + (img ? " pick-chip-img" : "") + (it.workshop ? " pick-chip-workshop" : "");
  const name = document.createElement("strong");
  name.textContent = it.label;
  const sub = document.createElement("small");
  sub.textContent = subOf(it);
  const parts = [thumbEl(it, img ? 64 : 28), name, ...(it.workshop ? [workshopPill(it)] : []), sub];
  if (it.href) {
    const a = document.createElement("a");
    a.href = adminURL(it.href);
    a.className = "pick-open";
    a.textContent = t("open", "ouvrir");
    parts.push(a);
  }
  chip.replaceChildren(...parts);
}

// The picker button and the preview, around a field; kindOf returns {kind, type}; currentOf,
// the designated id, or {id, type} when the value chooses its folder (image "folder/name").
function pickChrome(input, kindOf, onPick, currentOf) {
  const group = document.createElement("div");
  group.className = "input-group pick-group";
  input.before(group);
  group.append(input);
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "btn pick-btn";
  btn.innerHTML = svg(ICON.grid) + '<span class="visually-hidden"></span>';
  group.append(btn);
  const chip = document.createElement("p");
  chip.className = "pick-chip";
  chip.hidden = true;
  chip.setAttribute("aria-live", "polite");
  group.after(chip);
  const refOf = () => { const { kind, type } = kindOf(), c = currentOf(); return typeof c === "object" ? { kind, ...c } : { kind, type, id: c }; };
  const refresh = debounce(async () => {
    const { kind, type, id } = refOf();
    if (!kind || !id) { renderChip(chip, undefined); return; }
    const scope = scopeOf(kind, type, input);
    const it = await lookup(kind, id, scope);
    const now = refOf();
    if (now.id === id && now.kind === kind && now.type === type) renderChip(chip, it, kind, id, type, scope);
  }, 300);
  const sync = () => {
    const { kind } = kindOf();
    // A read-only field keeps its preview, without the button (batch 135).
    btn.hidden = !kind || input.readOnly || input.disabled;
    group.classList.toggle("pick-none", btn.hidden);
    // An image: the name of the field as well (a page has several).
    const what = kind === "images" ? (input.labels?.[0]?.textContent || "").replace(/\s*\*\s*$/, "").trim() : "";
    $(".visually-hidden", btn).textContent = kind ? t(`Pick ${KINDS[kind][0]} from the list${what ? ": " + what : ""}`,
      `Choisir ${KINDS[kind][0]} dans la liste${what ? " : " + what : ""}`) : "";
    btn.title = kind ? t(`Pick ${KINDS[kind][0]}`, `Choisir ${KINDS[kind][0]}`) : "";
    refresh();
  };
  btn.addEventListener("click", () => {
    const { kind, type } = kindOf();
    const scope = scopeOf(kind, type, input);
    picker.open(kind, { current: refOf().id, type, scope,
      onPick: (it) => { onPick(it); renderChip(chip, it, kind, it.id, type, scope); input.focus(); } });
  });
  // Alt+Down arrow opens the picker from the field (like a drop-down list).
  input.addEventListener("keydown", (ev) => { if (ev.altKey && ev.key === "ArrowDown" && !btn.hidden) { ev.preventDefault(); btn.click(); } });
  return { sync, refresh, chip };
}

function pickFields(root = document) {
  for (const input of $$("input[data-pick], input[data-pick-from]", root)) {
    if (input.dataset.pickReady) continue;
    input.dataset.pickReady = "1";
    const from = input.dataset.pickFrom ? document.getElementById(input.dataset.pickFrom) : null;
    const kindOf = () => parseKind(from ? PICK[from.value] : input.dataset.pick);
    // An image is named by its file; a field that expects a path says so:
    // data-pick-path="folder" ("gacha/x.png"), "root" (the same, preceded by "/").
    const mode = input.dataset.pickPath || "";
    const ui = pickChrome(input, kindOf, (it) => {
      const { kind, type } = kindOf();
      input.value = (kind === "images" && mode ? (mode === "root" ? "/" : "") + type + "/" : "") + it.id;
      input.dispatchEvent(new Event("input", { bubbles: true }));
      input.dispatchEvent(new Event("change", { bubbles: true }));
    }, () => {
      const v = input.value.trim(), { kind, type } = kindOf();
      if (kind !== "images") return v;
      // A "folder/name" path looks for the name in its folder.
      const i = v.lastIndexOf("/");
      return i < 0 ? { id: v, type } : { id: v.slice(i + 1), type: v.slice(0, i).replace(/^\/+/, "") };
    });
    input.addEventListener("input", ui.refresh);
    from?.addEventListener("change", ui.sync);
    ui.sync();
  }
  // The type-ahead pickers (batch W2) get the same button and the same preview.
  for (const box of $$("[data-picker]", root)) {
    const input = $("input[role=combobox]", box);
    const hidden = $("input[type=hidden]", box);
    const kind = ((box.dataset.picker || "").match(/\/search\/([a-z]+)/) || [])[1];
    if (!input || !KINDS[kind] || input.dataset.pickReady) continue;
    input.dataset.pickReady = "1";
    const current = () => (hidden && hidden.value) || (/^\d+$/.test(input.value.trim()) ? input.value.trim() : "");
    const ui = pickChrome(input, () => ({ kind, type: "" }), (it) => {
      input.value = it.label;
      if (hidden) hidden.value = it.id;
    }, current);
    input.addEventListener("picker-chosen", (ev) => { remember(kind, ev.detail); ui.refresh(); });
    input.addEventListener("input", ui.refresh);
    ui.sync();
  }
}

// ---- Reward lists "type:id:quantity:0:0" as rows (data-rewards) -----------------------------
const REWARD_TYPES = [[3, "zel"], [4, t("item", "objet")], [5, t("material", "matériau")], [6, t("unit", "unité")], [7, t("sphere", "sphère")],
  [8, t("gems", "gemmes")], [9, t("dungeon key", "clé de donjon")], [11, "karma"], [12, t("medal", "médaille")],
  [17, t("Summoner SP", "SP d'invocateur")], [18, t("Summoner arm", "arme d'invocateur")], [8000, t("summon ticket", "ticket d'invocation")],
  [8001, t("summon ticket (v2)", "ticket d'invocation (v2)")], [8002, t("guild tokens", "jetons de guilde")], [8004, t("event token", "jeton d'événement")],
  [8005, t("selector ticket", "ticket de sélecteur")]];
let rewardSeq = 0;
function rewardEditors() {
  for (const raw of $$("input[data-rewards]")) {
    const repeat = raw.dataset.rewards === "repeated";
    const box = document.createElement("div");
    box.className = "reward-editor";
    raw.before(box);
    const parse = () => {
      let daily = "";
      const rows = [];
      for (const part of raw.value.split(",").map((s) => s.trim()).filter(Boolean)) {
        const d = /^daily:(\d+)$/.exec(part);
        if (d) { daily = d[1]; continue; }
        const f = part.split(":");
        if (f.length < 5 || f.length > 6 || !f.every((x) => /^-?\d+$/.test(x))) return null;
        rows.push(f);
      }
      return { daily, rows };
    };
    const write = () => {
      const parts = $$(".reward-row", box).map((r) => {
        const f = r._fields.slice();
        f[0] = $("select", r).value;
        f[1] = PICK[f[0]] === "" ? "0" : ($(".reward-id", r).value.trim() || "0");
        f[2] = $(".reward-n", r).value.trim() || "0";
        const skill = $(".reward-skill", r);
        f.length = 5;
        if (f[0] === "6" && skill && skill.value.trim()) f[5] = skill.value.trim();
        return f.join(":");
      });
      const daily = $(".reward-daily", box)?.value.trim();
      if (daily) parts.unshift("daily:" + daily);
      raw.value = parts.join(",");
    };
    const row = (f) => {
      const li = document.createElement("li");
      li.className = "reward-row";
      li._fields = f.slice(0, 5);
      const n = rewardSeq++;
      li.innerHTML = `<div class="field"><label for="rw-t-${n}">Type</label><select class="select" id="rw-t-${n}">${REWARD_TYPES.map(([c, l]) =>
        `<option value="${c}">${l}</option>`).join("")}</select></div>
        <div class="field reward-id-field"><label for="rw-i-${n}">${t("Id", "Identifiant")}</label><input class="input mono reward-id" id="rw-i-${n}" inputmode="numeric" autocomplete="off" spellcheck="false" data-pick-from="rw-t-${n}"></div>
        <div class="field"><label for="rw-n-${n}">${t("Quantity", "Quantité")}</label><input class="input reward-n" id="rw-n-${n}" type="number" min="0" inputmode="numeric"></div>
        <div class="field reward-skill-field"><label for="rw-s-${n}">${t("Elgif skill", "Compétence Elgif")}</label><input class="input mono reward-skill" id="rw-s-${n}" inputmode="numeric" autocomplete="off" data-pick="skills"></div>
        <button type="button" class="btn btn-ghost btn-sm reward-del">${svg(ICON.trash)}<span class="visually-hidden">${t("Remove this reward", "Retirer cette récompense")}</span></button>`;
      const sel = $("select", li);
      if (!REWARD_TYPES.some(([c]) => String(c) === f[0])) sel.add(new Option(f[0] + t(" (unknown)", " (inconnu)"), f[0]));
      sel.value = f[0];
      $(".reward-id", li).value = f[1] === "0" ? "" : f[1];
      $(".reward-n", li).value = f[2];
      $(".reward-skill", li).value = f[5] || "";
      const skillField = () => { $(".reward-skill-field", li).hidden = sel.value !== "6"; };
      sel.addEventListener("change", () => { skillField(); write(); });
      skillField();
      li.addEventListener("input", write);
      $(".reward-del", li).addEventListener("click", () => { li.remove(); write(); });
      return li;
    };
    const render = () => {
      const p = parse();
      box.replaceChildren();
      if (!p) {
        const note = document.createElement("p");
        note.className = "hint";
        note.textContent = t("Form not recognised by the editor: edit the text below.", "Forme non reconnue par l'éditeur : modifiez le texte ci-dessous.");
        box.append(note);
        return;
      }
      const ol = document.createElement("ol");
      ol.className = "reward-rows";
      ol.append(...p.rows.map(row));
      const add = document.createElement("button");
      add.type = "button";
      add.className = "btn btn-ghost btn-sm";
      add.innerHTML = svg(ICON.plus) + t("Add a reward", "Ajouter une récompense");
      add.addEventListener("click", () => { const li = row(["8", "0", "1", "0", "0"]); ol.append(li); pickFields(li); write(); $("select", li).focus(); });
      const bar = document.createElement("div");
      bar.className = "cluster";
      bar.append(add);
      if (repeat) {
        const n = rewardSeq++;
        const d = document.createElement("div");
        d.className = "field reward-daily-field";
        d.innerHTML = `<label for="rw-d-${n}">${t("Paid runs per day", "Passages payés par jour")}</label><input class="input reward-daily" id="rw-d-${n}" type="number" min="1" max="100" inputmode="numeric" placeholder="${t("no cap", "sans plafond")}">`;
        $("input", d).value = p.daily;
        $("input", d).addEventListener("input", write);
        bar.append(d);
      }
      box.append(ol, bar);
      pickFields(box);
    };
    raw.addEventListener("change", render);
    raw.classList.add("reward-raw");
    render();
  }
}

// ---- Command palette: Ctrl+K (⌘K) or "/" ------------------------------------------------------
const palette = (() => {
  let dlg, q, list, status, ctl, mark, active = -1, seq = 0;
  const opts = () => $$("[role=option]", list);
  const pages = () => {
    const seen = new Set();
    return $$(".sidebar .nav a, #nav-dialog .nav a").filter((a) => !seen.has(a.href) && seen.add(a.href))
      .map((a) => ({ label: a.textContent.trim(), url: a.href, group: a.closest(".nav-group")?.querySelector(".nav-group-title")?.textContent.trim() || "" }));
  };
  function build() {
    dlg = document.createElement("dialog");
    dlg.className = "dialog palette";
    dlg.setAttribute("aria-label", t("Command palette", "Palette de commandes"));
    dlg.setAttribute("closedby", "any");
    dlg.innerHTML = `<div class="pick-search">${svg(ICON.search)}<input class="input" type="search" id="palette-q" autocomplete="off" spellcheck="false"
        placeholder="${t("Go to a page, search for a player, a unit, an item…", "Aller à une page, chercher un joueur, une unité, un objet…")}" role="combobox" aria-expanded="true" aria-controls="palette-list" aria-autocomplete="list" aria-describedby="palette-status"></div>
      <ul class="palette-list" id="palette-list" role="listbox" aria-label="${t("Results", "Résultats")}"></ul>
      <div class="pick-foot"><p class="pick-status" id="palette-status" role="status"></p>
      <span class="pick-keys">${t("<kbd>↑</kbd><kbd>↓</kbd> browse · <kbd>Enter</kbd> open · <kbd>Esc</kbd> close",
        "<kbd>↑</kbd><kbd>↓</kbd> parcourir · <kbd>Entrée</kbd> ouvrir · <kbd>Échap</kbd> fermer")}</span></div>`;
    document.body.append(dlg);
    mark = returnFocus(dlg);
    q = $("#palette-q", dlg); list = $("#palette-list", dlg); status = $("#palette-status", dlg);
    q.addEventListener("input", () => { renderPages(); search(); });
    q.addEventListener("keydown", (ev) => {
      const o = opts();
      if (ev.key === "Escape") { ev.preventDefault(); dlg.close(); }
      else if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
        ev.preventDefault();
        setActive(active + (ev.key === "ArrowDown" ? 1 : -1));
      } else if (ev.key === "Enter" && o.length) {
        ev.preventDefault();
        go(o[Math.max(active, 0)], ev.ctrlKey || ev.metaKey);
      }
    });
    list.addEventListener("click", (ev) => { const li = ev.target.closest("[role=option]"); if (li) go(li, ev.ctrlKey || ev.metaKey); });
    dlg.addEventListener("click", (ev) => { if (ev.target === dlg) dlg.close(); });
  }
  function setActive(i) {
    const o = opts();
    if (!o.length) { active = -1; q.removeAttribute("aria-activedescendant"); return; }
    active = (i + o.length) % o.length;
    o.forEach((el, j) => el.setAttribute("aria-selected", String(j === active)));
    q.setAttribute("aria-activedescendant", o[active].id);
    o[active].scrollIntoView({ block: "nearest" });
  }
  function go(li, newTab) {
    if (!li) return;
    if (newTab) window.open(li._url, "_blank", "noopener");
    else location.href = li._url;
  }
  function section(label) {
    const li = document.createElement("li");
    li.className = "palette-section";
    li.setAttribute("role", "presentation");
    li.textContent = label;
    return li;
  }
  function entry(url, label, sub, it, icon) {
    const li = document.createElement("li");
    li.id = "palette-opt-" + seq++;
    li.className = "palette-item";
    li.setAttribute("role", "option");
    li.setAttribute("aria-selected", "false");
    li._url = url;
    const lead = it ? thumbEl(it, 32) : Object.assign(document.createElement("span"), { className: "card-thumb pick-thumb", innerHTML: svg(icon) });
    const name = document.createElement("span");
    name.className = "palette-name";
    name.textContent = label;
    const small = document.createElement("small");
    small.textContent = sub;
    li.append(lead, name, small);
    return li;
  }
  let pageNodes = [];
  function renderPages() {
    const term = fold(q.value.trim());
    const found = pages().filter((p) => !term || fold(p.label + " " + p.group).includes(term)).slice(0, term ? 6 : 30);
    pageNodes = found.length ? [section("Pages"), ...found.map((p) => entry(p.url, p.label, p.group, null, ICON.page))] : [];
    list.replaceChildren(...pageNodes, ...$$(".palette-found", list));
    setActive(0);
  }
  const search = debounce(async () => {
    const term = q.value.trim();
    ctl?.abort();
    $$(".palette-found", list).forEach((n) => n.remove());
    if (term.length < 2) {
      status.textContent = term ? t("Type at least two characters to search the game.", "Tapez au moins deux caractères pour chercher dans le jeu.") :
        t("Admin pages; type to also search the game and the players.", "Pages de l'administration ; tapez pour chercher aussi dans le jeu et les joueurs.");
      return;
    }
    ctl = new AbortController();
    status.textContent = t("Searching…", "Recherche…");
    try {
      const { items: groups } = await getJSON("search", { q: term, format: "json" }, ctl.signal);
      const nodes = [];
      let n = 0;
      for (const g of groups) {
        const s = section(g.label);
        s.classList.add("palette-found");
        nodes.push(s);
        for (const it of g.items) {
          const url = adminURL(it.href || `search/${g.key}?q=${encodeURIComponent(it.id)}`);
          const li = entry(url, it.label, subOf(it) + " · " + it.id, it);
          li.classList.add("palette-found");
          nodes.push(li);
          n++;
        }
        if (g.more) {
          const li = entry(adminURL(`search/${g.key}?q=${encodeURIComponent(term)}`), t(`All results: ${g.label.toLowerCase()}`, `Tous les résultats : ${g.label.toLowerCase()}`), t("search page", "page de recherche"), null, ICON.search);
          li.classList.add("palette-found");
          nodes.push(li);
        }
      }
      list.append(...nodes);
      const np = pageNodes.length ? pageNodes.length - 1 : 0;
      status.textContent = t(`${np ? np + " page(s) and " : ""}${n} result(s) in the game and the players.`,
        `${np ? np + " page(s) et " : ""}${n} résultat(s) dans le jeu et les joueurs.`);
      if (active < 0) setActive(0);
    } catch (e) {
      if (e.name !== "AbortError") status.textContent = t("The search failed.", "La recherche a échoué.");
    }
  }, 200);
  return {
    open() {
      if (!dlg) build();
      if (dlg.open) return;
      q.value = "";
      renderPages();
      search();
      mark();
      dlg.showModal();
      q.focus();
    },
  };
})();

function paletteKeys() {
  for (const b of $$("[data-palette]")) { b.hidden = false; b.addEventListener("click", () => palette.open()); }
  document.addEventListener("keydown", (ev) => {
    const t = ev.target;
    const typing = t instanceof HTMLElement && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)) && !t.closest("dialog:not([open])");
    if ((ev.key === "k" || ev.key === "K") && (ev.ctrlKey || ev.metaKey) && !ev.altKey) { ev.preventDefault(); palette.open(); }
    else if (ev.key === "/" && !typing && !ev.ctrlKey && !ev.metaKey && !document.querySelector("dialog[open]")) { ev.preventDefault(); palette.open(); }
  });
}

// ---- Filters that follow typing (GET forms marked data-live-search) ---------------------------
// The page is requested again as it is and the results area replaced: same rendering as
// without script, address kept up to date (it can be shared, and going back works).
function liveSearch() {
  for (const form of $$("form[data-live-search]")) liveForm(form);
}
function liveForm(form) {
  const target = $(form.dataset.liveSearch);
  if (!target) return;
  const q = $("input[name=q]", form);
  let said = $("[data-live-status]", form);
  if (!said) {
    said = Object.assign(document.createElement("p"), { className: "visually-hidden" });
    said.setAttribute("role", "status");
    form.append(said);
  }
  let ctl;
  const run = debounce(async () => {
    const params = new URLSearchParams(new FormData(form));
    for (const [k, v] of [...params]) if (v === "" || k === "csrf") params.delete(k);
    const url = form.action + (params.toString() ? "?" + params : "");
    ctl?.abort();
    ctl = new AbortController();
    try {
      const res = await fetch(url, { signal: ctl.signal, headers: { Accept: "text/html" }, credentials: "same-origin" });
      if (!res.ok) return;
      const doc = new DOMParser().parseFromString(await res.text(), "text/html");
      const fresh = doc.querySelector(form.dataset.liveSearch);
      if (!fresh) return;
      target.replaceChildren(...fresh.childNodes);
      history.replaceState(null, "", url);
      localTimes(target);
      copyButtons(target);
      sortableTables(target);
      said.textContent = ($("[role=status]", target) || $("caption, h2", target))?.textContent.trim() || "";
      const term = q ? q.value.trim() : "";
      for (const a of $$(".kind-chip", form)) {
        const u = new URL(a.href);
        u.search = term ? "?q=" + encodeURIComponent(term) : "";
        a.href = u;
      }
    } catch { /* the page stays as it was */ }
  }, 300);
  form.addEventListener("input", (ev) => { if (ev.target.matches("input[type=search], input[type=text], input[type=number], input:not([type])")) run(); });
  form.addEventListener("change", (ev) => { if (ev.target.matches("select, input[type=checkbox], input[type=radio], input[type=date], input[type=datetime-local]")) run(); });
}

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
  for (const box of $$("[data-sprite]")) box.addEventListener("change", () => {
    const q = new URLSearchParams();
    for (const i of $$("input[name^=sprite_]", box)) if (i.type != "file" && (!/radio|checkbox/.test(i.type) || i.checked)) q.append(i.name, i.value);
    for (const img of $$("[data-sprite-img]", box)) img.src = img.dataset.spriteImg + "?" + q;
  });
}

localTimes();
countdowns();
confirmForms();
busyButtons();
passwordToggles();
copyButtons();
toasts();
sortableTables();
jsonEditors();
pickers();
rewardEditors();
pickFields();
paletteKeys();
liveSearch();
tabs();
dialogs();
invalidSync();
bulkFiles();
foldFollow();
crops();
anchors();
spriteLive();
// Focus on the first field in error (the error summary links to it as well).
$("[data-focus-first-error] [aria-invalid=true]")?.focus();
