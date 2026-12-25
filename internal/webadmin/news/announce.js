// "Announce something": the notification follows what is typed, and each date typed in server
// time says what it is where the reader is. The page works without this script.
const zone = document.querySelector("[data-server-zone]")?.dataset.serverZone;

// The instant of a wall-clock time in the server's zone: the offset is read from Intl, so that
// it follows summer time.
const instantIn = (value) => {
  const utc = Date.parse(`${value}Z`);
  if (Number.isNaN(utc)) return null;
  try {
    const parts = new Intl.DateTimeFormat("en-GB", {
      timeZone: zone, hourCycle: "h23", year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit",
    }).formatToParts(new Date(utc));
    const get = (type) => parts.find((p) => p.type === type).value;
    const wall = Date.parse(`${get("year")}-${get("month")}-${get("day")}T${get("hour")}:${get("minute")}Z`);
    return new Date(utc - (wall - utc));
  } catch {
    return null;
  }
};

for (const out of document.querySelectorAll("[data-local-of]")) {
  const field = document.getElementById(out.dataset.localOf);
  const show = () => {
    const at = field.value && zone ? instantIn(field.value) : null;
    out.hidden = !at;
    if (at) {
      out.querySelector("b").textContent = new Intl.DateTimeFormat(document.documentElement.lang, { dateStyle: "medium", timeStyle: "short" }).format(at);
    }
  };
  field.addEventListener("input", show);
  show();
}

for (const field of document.querySelectorAll("[data-mirror]")) {
  const out = document.getElementById(field.dataset.mirror);
  if (!out) continue; // no notification in this language yet
  const copy = () => {
    out.textContent = field.value.trim() || field.placeholder;
  };
  field.addEventListener("input", copy);
}
