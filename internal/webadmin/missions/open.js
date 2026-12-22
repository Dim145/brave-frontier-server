// "Open or close something": the sentence, the notes and the week follow what is typed. The
// server writes them: this script asks for the same page and takes its live part. Without it,
// the button "Read it back" does the same.
const form = document.querySelector("[data-open-when]");
if (form) {
  const offset = Number(form.dataset.offset) || 0;

  const localHour = (value) => {
    const m = /^(\d\d):(\d\d)$/.exec(value);
    if (!m) return "";
    const minutes = Number(m[1]) * 60 + Number(m[2]) - offset / 60 - new Date().getTimezoneOffset();
    const at = ((minutes % 1440) + 1440) % 1440;
    return `${String(Math.floor(at / 60)).padStart(2, "0")}:${String(at % 60).padStart(2, "0")}`;
  };
  const hours = () => {
    for (const out of form.querySelectorAll("[data-local-of]")) {
      const text = localHour(document.getElementById(out.dataset.localOf).value);
      out.hidden = !text;
      out.querySelector("b").textContent = text;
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
    hours();
    clearTimeout(timer);
    timer = setTimeout(refresh, 250);
  });
  form.querySelector("[data-open-refresh]")?.setAttribute("hidden", "");
  hours();
}
