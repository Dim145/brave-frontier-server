// Admin: the JSON fields (textarea[data-json]), loaded by admin.js on the pages that have one.
// Without it the field is a plain text area, checked by the server.

let $$, t;

export default (kit) => {
  ({ $$, t } = kit);
  jsonEditors();
};

// Tab, Escape, validation.
function jsonEditors() {
  for (const ta of $$("textarea[data-json]")) {
    ta.addEventListener("keydown", (ev) => {
      if (ev.key === "Tab" && !ev.shiftKey && !ev.altKey && !ev.ctrlKey && !ev.metaKey && ta.dataset.tabTrap !== "off") {
        ev.preventDefault();
        ta.setRangeText("  ", ta.selectionStart, ta.selectionEnd, "end");
      } else if (ev.key === "Escape") {
        ta.dataset.tabTrap = "off";
        ta.blur();
      }
    });
    ta.addEventListener("focus", () => { ta.dataset.tabTrap = "on"; });
    // Tab inserts two spaces: the keyboard way out (Escape) is told next to the field.
    const described = (ta.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean);
    if (!described.some((id) => /Échap|Escape/.test(document.getElementById(id)?.textContent || ""))) {
      const hint = document.createElement("p");
      hint.className = "hint";
      hint.id = ta.id + "-keyboard";
      hint.textContent = t("Tab inserts two spaces; Escape returns focus to the page.", "Tabulation : deux espaces ; Échap rend le focus à la page.");
      ta.after(hint);
      ta.setAttribute("aria-describedby", described.concat(hint.id).join(" "));
    }
    const status = document.getElementById(ta.dataset.json);
    const validate = document.querySelector(`[data-json-validate="${ta.id}"]`);
    validate?.removeAttribute("hidden");
    validate?.addEventListener("click", () => {
      try {
        JSON.parse(ta.value);
        if (status) { status.textContent = t("Valid JSON.", "JSON valide."); status.className = "json-status field-error ok"; }
        ta.removeAttribute("aria-invalid");
      } catch (e) {
        const m = /position (\d+)/.exec(e.message);
        let where = "";
        if (m) {
          const pos = Number(m[1]);
          const before = ta.value.slice(0, pos).split("\n");
          where = t(` (line ${before.length}, column ${before.at(-1).length + 1})`, ` (ligne ${before.length}, colonne ${before.at(-1).length + 1})`);
        }
        if (status) { status.textContent = t("Invalid JSON", "JSON invalide") + where + t(": ", " : ") + e.message; status.className = "json-status field-error"; }
        ta.setAttribute("aria-invalid", "true");
      }
    });
  }
}
