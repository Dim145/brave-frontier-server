// Public site: local times, countdowns, choices kept from page to page, a few motion touches.
// Every piece is optional: the site works without JavaScript or without any API used here.
// Every text the script shows exists in English and in French.
const fr = document.documentElement.lang === "fr";
const t = (en, french) => (fr ? french : en);
const pad = (n) => String(n).padStart(2, "0");

for (const el of document.querySelectorAll("time[data-local]")) {
  const d = new Date(el.getAttribute("datetime"));
  if (Number.isNaN(d.getTime())) continue;
  // data-offset: how far ahead of UTC the displayed (server) time is, in seconds.
  const off = +(el.dataset.offset || 0), loc = d.getTimezoneOffset() * -60;
  if (loc === off) continue;
  const span = document.createElement("span");
  span.className = "local subtle";
  const sameDay = Math.floor((d / 1e3 + loc) / 86400) === Math.floor((d / 1e3 + off) / 86400);
  const day = sameDay ? "" : `${d.toLocaleDateString(t("en-GB", "fr-FR"), { weekday: "short", day: "numeric", month: "short" })} `;
  const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  span.textContent = t(` (${day}${hm} your time)`, ` (${day}${hm}, votre heure)`);
  el.after(span);
}

const counters = Array.from(document.querySelectorAll("[data-countdown]"));
function tick() {
  const now = Date.now();
  for (const el of counters) {
    const end = Date.parse(el.dataset.countdown);
    if (Number.isNaN(end)) continue;
    let s = Math.max(0, Math.round((end - now) / 1000));
    const d = Math.floor(s / 86400);
    s -= d * 86400;
    const h = Math.floor(s / 3600);
    s -= h * 3600;
    const m = Math.floor(s / 60);
    const parts = t([d && `${d}d`, (d || h) && `${h}h`, `${m}m`], [d && `${d} j`, (d || h) && `${h} h`, `${m} min`]);
    el.textContent = parts.filter(Boolean).join(" ");
  }
}
if (counters.length) {
  tick();
  setInterval(tick, 60_000);
}

// Unit page: the view (radio buttons and CSS) is kept for the next unit pages of the tab; once
// "Battle" is chosen, the other sequences are preloaded, unless the visitor wants less motion
// or less data.
const views = document.querySelectorAll('input[name="unit-view"]');
if (views.length) {
  const preload = () => {
    if (matchMedia("(prefers-reduced-motion: reduce)").matches || navigator.connection?.saveData) return;
    for (const img of document.querySelectorAll('.unit-sprite img[loading="lazy"]')) img.loading = "eager";
  };
  let saved = null;
  try {
    saved = sessionStorage.getItem("bf-unit-view");
  } catch {
    // storage refused: the choice does not follow, nothing else changes
  }
  for (const input of views) {
    if (input.value === saved) input.checked = true;
    if (input.value === "battle" && input.checked) preload();
    input.addEventListener("change", () => {
      if (input.value === "battle") preload();
      try {
        sessionStorage.setItem("bf-unit-view", input.value);
      } catch {
        // same
      }
    });
  }
}

// Unit list: the links, the filters and the address follow the "Compare" boxes.
const cf = document.getElementById("compare-form");
if (cf) {
  const sel = (s, r = document) => Array.from(r.querySelectorAll(s));
  const boxes = sel('[name="pick"][form="compare-form"]');
  const kept = sel('[type="hidden"][name="pick"]', cf).map((i) => i.value);
  const form = document.querySelector("form.filters");
  cf.querySelector("[data-keep-button]").hidden = true;
  for (const b of boxes) b.addEventListener("change", () => {
    const picks = [...kept, ...boxes.filter((x) => x.checked).map((x) => x.value)].slice(0, 4);
    const fix = (u) => {
      u.searchParams.delete("pick");
      for (const p of picks) u.searchParams.append("pick", p);
      return u.pathname + u.search + u.hash;
    };
    for (const a of sel("a[href]")) {
      const u = new URL(a.href);
      if (u.origin === location.origin && u.pathname === "/units") a.href = fix(u);
    }
    if (form) {
      sel('[name="pick"]', form).forEach((i) => i.remove());
      for (const p of picks) form.append(Object.assign(document.createElement("input"), { type: "hidden", name: "pick", value: p }));
    }
    history.replaceState(history.state, "", fix(new URL(location.href)));
    cf.querySelector("[data-pick-count]").textContent = picks.length;
    cf.classList.toggle("has-picks", picks.length > 0);
  });
}

// "Pause animations" (header): the checkbox works on its own for the page at hand (CSS); the
// choice is kept in local storage (no cookie) and given back to the next pages.
const calm = document.getElementById("calm");
const store = (k, v) => {
  try {
    return v === undefined ? localStorage.getItem(k) : v ? localStorage.setItem(k, v) : localStorage.removeItem(k);
  } catch {
    // storage refused: the choice lasts for this page only
  }
};
if (calm) {
  if (store("bf-calm")) calm.checked = true;
  calm.addEventListener("change", () => store("bf-calm", calm.checked ? "1" : ""));
}
const still = () => calm?.checked || matchMedia("(prefers-reduced-motion: reduce)").matches;

// Home page, Brave Burst: the burst's images are fetched when a plate is about to be chosen
// (pointer over it, or focus), not on the click, unless the visitor saves data or wants less
// motion (on a touch screen, the first plate's after the page); choosing the plate already
// chosen plays the burst again.
const hud = document.querySelector(".hud");
if (hud) {
  let last = hud.querySelector("input:checked");
  const warm = (e) => {
    const n = e.target.closest?.(".unit-plate")?.querySelector("input")?.id.slice(3);
    if (!n || still() || navigator.connection?.saveData) return;
    for (const img of document.querySelectorAll(`.c-${n} img, .k-${n} img`)) img.loading = "eager";
  };
  hud.addEventListener("pointerover", warm);
  hud.addEventListener("focusin", warm);
  onload = () => matchMedia("(pointer:coarse)").matches && warm({ target: hud.querySelector("label") });
  hud.addEventListener("click", (e) => {
    const i = e.target;
    if (i.name !== "bb") return;
    if (i === last) {
      i.checked = false;
      void i.offsetWidth; // the burst's rules stop applying, then start again
      i.checked = true;
    }
    last = i;
  });
}

// Cross-document view transitions (CSS, without reduced motion): none between two addresses of
// the same page (filters, sorting, pages, language) nor while animations are paused; from a unit
// card, its picture grows into the unit page's artwork.
addEventListener("pageswap", (e) => {
  const vt = e.viewTransition, to = e.activation?.entry?.url;
  if (!vt || !to) return;
  const u = new URL(to);
  if (still() || u.pathname === location.pathname) return vt.skipTransition();
  const img = u.origin === location.origin && document.querySelector(`.unit-card:has(a[href="${u.pathname + u.search}"]) .thumb`);
  if (img) {
    img.style.viewTransitionName = "unit-art";
    vt.finished.finally(() => (img.style.viewTransitionName = ""));
  }
});

// A picture that fails to load (the battle images are rate-limited) is hidden: the CSS stand-in
// under it shows, not the browser's broken-image glyph.
// The images that failed before this script ran are found by their state.
const broken = (i) => i.matches?.(".unit-stage img, img.px") && i.classList.add("broken");
addEventListener("error", (e) => broken(e.target), true);
for (const i of document.images) if (i.complete && i.currentSrc && !i.naturalWidth) broken(i);
