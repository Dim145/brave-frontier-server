// Live rates of the weights page (weights.go, docs/web/gates.md): each changed weight, each
// removed line recomputes the chance of each unit and the share of each rarity, like the
// server's pull (uniform over the positive weights). Without script, "Validate as a dry run"
// does the same computation on the server side.
const form = document.querySelector("form[data-pool]");
const fr = document.documentElement.lang === "fr";

if (form) {
  const fmt = (v) => {
    const s = v !== 0 && v < 1 ? v.toFixed(2) : v.toFixed(1);
    return fr ? s.replace(".", ",") + " %" : s + "%";
  };
  const num = (n) => n.toLocaleString(fr ? "fr-FR" : "en-US");
  const setRate = (box, pct) => {
    if (!box) return;
    const width = String(Math.round(pct * 1000) / 1000);
    for (const rect of box.querySelectorAll("rect.fill, rect.shine")) rect.setAttribute("width", width);
    const value = box.querySelector(".rate-value");
    if (value) value.textContent = fmt(pct);
  };
  // The lines of the other pages of the pool count through data-elsewhere.
  const rarities = [...form.querySelectorAll("[data-rarity-total]")];
  const update = () => {
    const byRarity = new Map(rarities.map((el) => [el.dataset.rarityTotal, Number(el.dataset.elsewhere) || 0]));
    let total = [...byRarity.values()].reduce((a, b) => a + b, 0);
    const lines = [...form.querySelectorAll("tr[data-line]")].map((tr) => {
      const off = tr.querySelector("input[name=removed]")?.checked;
      const w = Number.parseInt(tr.querySelector("input[name=weight]")?.value ?? "", 10);
      const weight = !off && Number.isFinite(w) && w > 0 ? w : 0;
      const r = tr.dataset.rarity ?? "0";
      total += weight;
      byRarity.set(r, (byRarity.get(r) ?? 0) + weight);
      tr.classList.toggle("row-error", Boolean(off));
      return { tr, weight };
    });
    for (const { tr, weight } of lines) {
      const cell = tr.querySelector("[data-chance]");
      if (cell) cell.textContent = fmt(total > 0 ? (100 * weight) / total : 0);
    }
    for (const el of rarities) setRate(el, total > 0 ? (100 * byRarity.get(el.dataset.rarityTotal)) / total : 0);
    const tw = form.querySelector("[data-total-weight]");
    if (tw) tw.textContent = num(total);
    const status = form.querySelector("[data-rates-status]");
    if (status) status.textContent = fr ? `Taux recalculés : poids total ${num(total)}.` : `Rates recomputed: total weight ${num(total)}.`;
  };
  form.addEventListener("input", (ev) => {
    if (ev.target instanceof HTMLInputElement && (ev.target.name === "weight" || ev.target.name === "removed")) update();
  });
  form.addEventListener("change", (ev) => {
    if (ev.target instanceof HTMLInputElement && ev.target.name === "removed") update();
  });
}
