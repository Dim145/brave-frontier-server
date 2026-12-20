// Image generation pages (docs/web/imagegen.md). The job page follows its job and reloads when
// it ends; the trial form shows the estimate of what is chosen. Without script, the job page
// has a Refresh link and the form shows the estimate of its defaults.
const poll = document.querySelector("[data-ig-poll]");
if (poll) {
  const url = poll.getAttribute("data-ig-poll");
  const state = poll.getAttribute("data-ig-state");
  let delay = 3000;
  const check = async () => {
    try {
      const res = await fetch(url, { headers: { Accept: "application/json" }, cache: "no-store", credentials: "same-origin" });
      if (res.ok) {
        const v = await res.json();
        if (v.state !== state) {
          location.reload();
          return;
        }
      }
    } catch {
      // Network: try again later.
    }
    delay = Math.min(delay * 1.5, 15000);
    setTimeout(check, delay);
  };
  setTimeout(check, delay);
}

const form = document.querySelector("form[data-ig-price]");
if (form) {
  const out = form.querySelector("[data-ig-estimate]");
  const price = Number(form.getAttribute("data-ig-price"));
  const double = form.getAttribute("data-ig-double") || "";
  const fr = form.getAttribute("data-ig-lang") === "fr";
  const usd = (micros) => {
    let [whole, frac = ""] = (micros / 1e6).toFixed(6).split(".");
    frac = frac.replace(/0+$/, "").padEnd(2, "0");
    return fr ? `${whole},${frac} $` : `$${whole}.${frac}`;
  };
  const update = () => {
    const n = Number.parseInt(form.elements.namedItem("images")?.value ?? "1", 10) || 1;
    const res = form.elements.namedItem("resolution")?.value ?? "";
    const factor = double !== "" && res === double ? 2 : 1;
    if (out) out.textContent = usd(price * n * factor);
  };
  form.addEventListener("change", update);
  update();
}
