// The journey of a gift (journey.go): the sentence, the Presents box, the numbers and the dates
// follow what is typed. The server writes them: the script sends the form with op=read, which
// saves nothing, and takes the live parts of the answer. Without it, each step works the same.
const pad = (n) => String(n).padStart(2, "0");

// The start in the reader's own time, when it is not the server's.
const localHours = () => {
  for (const el of document.querySelectorAll("[data-instant]")) {
    const d = new Date(Number(el.dataset.instant) * 1000);
    const here = `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
    el.hidden = el.dataset.server === here;
    el.querySelector("b").textContent = d.toLocaleString(document.documentElement.lang, { weekday: "long", day: "numeric", month: "long", hour: "2-digit", minute: "2-digit" });
  }
};
localHours();

const form = document.querySelector("[data-gift-journey]");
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
      localHours();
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
    // A unit or an item was picked: its row takes its picture and its name.
    const field = ev.target;
    if (!/^lot\d+_id$/.test(field.name) || !/^\d+$/.test(field.value)) return;
    const again = document.createElement("button");
    again.name = "op";
    again.value = "read";
    again.hidden = true;
    again.formAction = `${form.action}#gc-lots`;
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
