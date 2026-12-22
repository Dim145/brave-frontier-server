// Script of a player's sheet (docs/web/players.md). The page works without it.
// 1. The composer "Give…" on the card: the sentence is written as one types, and its button
//    sends at once (without script, it leads to a page that reads the sentence back).
// 2. The unit filters act without reloading the page.
const locale = document.documentElement.lang === "fr" ? "fr-FR" : "en-US";

for (const form of document.querySelectorAll("form[data-give]")) {
  const live = form.querySelector("[data-give-live]");
  const go = form.querySelector("[data-give-go]");
  if (!live || !go) continue; // the page that reads back
  const label = go.textContent;
  const names = new Map(); // picker name -> name picked
  const update = () => {
    const kind = form.querySelector("input[name=kind]:checked");
    const raw = form.elements.count.value.replace(/\s/g, "") || "1";
    const n = /^\d+$/.test(raw) ? Number(raw) : 0;
    let name = "";
    if (kind?.value === "unit" || kind?.value === "item") name = form.elements[kind.value + "_id"].value ? names.get(kind.value) ?? form.elements[kind.value + "_id_q"].value : "";
    const ready = n > 0 && kind && (!kind.dataset.what.includes("{name}") || name !== "");
    live.hidden = !ready;
    if (ready) {
      const what = n === 1 && kind.dataset.one ? kind.dataset.one : kind.dataset.what.replace("{n}", () => n.toLocaleString(locale)).replace("{name}", () => name);
      live.textContent = form.dataset.sentence.replace("{what}", () => what);
    }
    go.value = ready ? "send" : "check";
    go.textContent = ready ? form.dataset.send : label;
  };
  for (const kind of ["unit", "item"]) {
    form.elements[kind + "_id_q"].addEventListener("picker-chosen", (ev) => { names.set(kind, ev.detail.label); update(); });
  }
  form.addEventListener("input", update);
  form.addEventListener("change", update);
  update();
}

const filters = document.querySelector("form[data-unit-filters]");
const grid = document.getElementById("pl-units");
if (filters && grid?.dataset.count) {
  const count = document.getElementById("leg-units");
  const all = count.textContent;
  const tiles = [...grid.children];
  const apply = () => {
    const { element, rarity, state } = Object.fromEntries(new FormData(filters));
    let n = 0;
    for (const li of tiles) {
      const on = (!element || li.dataset.element === element) && (!rarity || li.dataset.rarity === rarity) && (!state || li.dataset.state.split(" ").includes(state));
      li.hidden = !on;
      if (on) n++;
    }
    count.textContent = element || rarity || state ? grid.dataset.count.replace("{n}", n.toLocaleString(locale)) : all;
  };
  filters.addEventListener("change", apply);
  filters.addEventListener("submit", (ev) => { ev.preventDefault(); apply(); });
  filters.querySelector("button[type=submit]").hidden = true;
  apply(); // values the browser kept
} else if (filters) {
  filters.addEventListener("change", () => filters.requestSubmit());
}
