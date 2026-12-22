// "Dress the game for an occasion": the sentence and the notes follow what is typed. The server
// writes them: this script asks for the same page and takes its live part. Without it, the
// button "Read it back" does the same.
const form = document.querySelector("[data-dress-when]");
if (form) {
  const offset = Number(form.dataset.offset) || 0;
  const lang = document.documentElement.lang || undefined;

  // The typed time is the server's; next to it, the same instant where the reader is.
  const local = () => {
    for (const out of form.querySelectorAll("[data-local-of]")) {
      const typed = Date.parse(`${document.getElementById(out.dataset.localOf).value}Z`);
      const at = new Date(typed - offset * 1000);
      out.hidden = Number.isNaN(typed) || -at.getTimezoneOffset() * 60 === offset;
      if (!out.hidden) out.querySelector("b").textContent = at.toLocaleString(lang, { dateStyle: "medium", timeStyle: "short" });
    }
  };

  let timer, asked;
  const refresh = async () => {
    asked?.abort();
    asked = new AbortController();
    try {
      const url = `${form.dataset.live}?${new URLSearchParams(new FormData(form))}`;
      const res = await fetch(url, { signal: asked.signal });
      if (!res.ok) return;
      const page = new DOMParser().parseFromString(await res.text(), "text/html");
      for (const part of form.querySelectorAll("[data-live-part]")) {
        const next = page.getElementById(part.id);
        if (next) part.replaceChildren(...next.childNodes);
      }
    } catch (e) {
      if (e.name !== "AbortError") throw e;
    }
  };
  form.addEventListener("input", () => {
    local();
    clearTimeout(timer);
    timer = setTimeout(refresh, 250);
  });
  form.querySelector("[data-dress-refresh]")?.setAttribute("hidden", "");
  local();
}
