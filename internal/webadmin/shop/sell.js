// The form of an offer (sell.go): the sentence, the opinion on the price and the player's page
// follow what is typed. The server writes them: the script sends the form with op=read, which
// saves nothing, and takes the live parts of the answer. Without it, "Check" does the same.
const form = document.querySelector("[data-sell]");
if (form) {
  let timer, asked;
  const refresh = async () => {
    asked?.abort();
    asked = new AbortController();
    const body = new URLSearchParams(new FormData(form));
    body.set("op", "read");
    try {
      const res = await fetch(form.action, { method: "POST", body, signal: asked.signal });
      if (!res.ok || res.redirected) return;
      const page = new DOMParser().parseFromString(await res.text(), "text/html");
      for (const part of form.querySelectorAll("[data-live-part]")) {
        const next = page.getElementById(part.id);
        if (next && next.innerHTML !== part.innerHTML) part.replaceChildren(...next.childNodes);
      }
    } catch (e) {
      if (e.name !== "AbortError") throw e;
    }
  };
  const later = () => {
    clearTimeout(timer);
    timer = setTimeout(refresh, 250);
  };
  form.addEventListener("input", later);
  form.addEventListener("change", (ev) => {
    // A thing was picked: its row takes its picture and its name.
    const row = /^(lot|cost)\d+_id$/.exec(ev.target.name);
    if (!row || !/^\d+$/.test(ev.target.value)) return later();
    const again = document.createElement("button");
    again.name = "op";
    again.value = "read";
    again.hidden = true;
    again.formAction = `${form.action}#${row[1] === "lot" ? "sh-content" : "sh-price"}`;
    form.append(again);
    form.requestSubmit(again);
  });
  form.addEventListener("submit", () => clearTimeout(timer));

  for (const step of form.querySelectorAll("[data-step]")) {
    const input = step.querySelector("input");
    for (const button of step.querySelectorAll("button")) {
      button.hidden = false;
      button.addEventListener("click", () => {
        const n = (Number(input.value) || 0) + Number(button.dataset.by);
        input.value = Math.min(Number(input.max), Math.max(1, n));
        input.dispatchEvent(new Event("input", { bubbles: true }));
      });
    }
  }
}
