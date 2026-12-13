// Public site: the visitor's local time next to the server's, the countdowns to the
// switchovers, and the view chosen on a unit page, kept from one unit page to the next.
// Nothing else; the site reads without JavaScript.
// The language of the page: every text the script shows exists in English and in French.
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

// Unit page: "Artwork", "Alternate art" or "Battle" is chosen without script (radio buttons and
// CSS). The script remembers the choice for the next unit pages of the tab (a page without that
// view keeps "Artwork") and, once the "Battle" view
// is chosen, preloads the other sequences (otherwise requested when they are chosen), unless
// the visitor wants less motion or less data.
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

// Unit list: the links, the filters and the address follow the "Compare" boxes (batch 132b).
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
