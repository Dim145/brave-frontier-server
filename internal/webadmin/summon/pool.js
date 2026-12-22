// The pool by intentions (docs/web/gates.md): the total of the shares and the chances follow what
// is typed. The server's figures are the reference; without this script, each button of the form
// computes the same.
const form = document.querySelector("form[data-guided]");

if (form) {
  const fr = document.documentElement.lang === "fr";
  const full = 10000;
  const text = (key, n) => form.dataset[key].replace("{n}", n);
  const pct = (hundredths) => {
    const s = (Math.abs(hundredths) / 100).toFixed(hundredths % 100 ? 2 : 0).replace(/(\.\d)0$/, "$1");
    return fr ? s.replace(".", ",") + " %" : s + "%";
  };
  const one = (p) => Math.round(1 / p).toLocaleString(fr ? "fr-FR" : "en-US");
  const odds = (p) => (p <= 0 ? form.dataset.none : p > 0.4 ? text("oddsPct", pct(Math.round(p * full))) : text("odds", one(p)));
  const against = (p) => (p <= 0 ? "0" : p > 0.4 ? pct(Math.round(p * full)) : text("in", one(p)));
  // Hundredths of a percent, null for what is not a share.
  const share = (input) => {
    const m = /^\s*(\d{0,3})(?:[.,](\d{0,2}))?\s*$/.exec(input.value);
    if (!m || (!m[1] && !m[2])) return null;
    const v = Number(m[1] || 0) * 100 + Number((m[2] || "").padEnd(2, "0"));
    return v <= full ? v : null;
  };
  const rows = [...form.querySelectorAll("[data-share-row]")];
  const cards = [...form.querySelectorAll("[data-boosted]")];
  const boost = (card) => Number(card.querySelector("input:checked")?.value ?? 1);
  // Parts of the units that are not on a card: they do not move while typing.
  const fixed = new Map(rows.map((r) => [r.dataset.rarity, Number(r.dataset.parts)]));
  for (const c of cards) fixed.set(c.dataset.rarity, fixed.get(c.dataset.rarity) - boost(c));

  const update = () => {
    const parts = new Map(fixed);
    for (const c of cards) parts.set(c.dataset.rarity, parts.get(c.dataset.rarity) + boost(c));
    const shares = new Map();
    let sum = 0;
    for (const row of rows) {
      const r = row.dataset.rarity;
      const v = share(row.querySelector("[data-share]")) ?? 0;
      sum += v;
      shares.set(r, v / full);
      for (const rect of row.querySelectorAll("rect.fill, rect.shine")) rect.setAttribute("width", String(v / 100));
      row.querySelector("[data-each]").hidden = v === 0;
      row.querySelector("[data-zero]").hidden = v !== 0;
      row.querySelector("[data-each-odds]").textContent = parts.get(r) ? odds(v / full / parts.get(r)) : "";
    }
    for (const c of cards) {
      const r = c.dataset.rarity, b = boost(c), s = shares.get(r) ?? 0, n = parts.get(r);
      const alone = n === b;
      c.querySelector("[data-odds-with]").textContent = odds((s * b) / n);
      c.querySelector("[data-odds-without]").textContent = against(s / (n - b + 1));
      c.querySelector("[data-odds-alone]").hidden = !alone;
      c.querySelector("[data-odds-against]").hidden = alone;
    }
    const total = form.querySelector("[data-total]");
    total.classList.toggle("gt-total-off", sum !== full);
    total.querySelector("[data-sum]").textContent = pct(sum);
    total.querySelector("[data-gap]").textContent = sum === full ? "" : text(sum < full ? "left" : "over", pct(full - sum));
  };
  form.addEventListener("input", (ev) => {
    if (ev.target.matches("[data-share], [data-boosted] input")) update();
  });
  // Enter in the search looks for units, instead of checking the gate.
  form.querySelector("#pool-q")?.addEventListener("keydown", (ev) => {
    if (ev.key !== "Enter") return;
    ev.preventDefault();
    form.querySelector("[data-find]").click();
  });
}
