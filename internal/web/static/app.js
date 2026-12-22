// go-mailer admin: small progressive enhancements (the UI works without JS).

// Confirm destructive actions.
document.addEventListener("submit", (e) => {
  const msg = e.target.getAttribute("data-confirm");
  if (msg && !window.confirm(msg)) e.preventDefault();
});

// Copy buttons: [data-copy] copies the sibling input/textarea,
// [data-copy-code] copies the code block next to it.
async function copyText(text, btn) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const ta = document.createElement("textarea");
    ta.value = text;
    document.body.appendChild(ta);
    ta.select();
    document.execCommand("copy");
    ta.remove();
  }
  btn.classList.add("copied");
  const label = [...btn.childNodes].find((n) => n.nodeType === 3 && n.textContent.trim());
  const old = label ? label.textContent : null;
  if (label) label.textContent = "Copied";
  setTimeout(() => {
    btn.classList.remove("copied");
    if (label) label.textContent = old;
  }, 1600);
}

document.addEventListener("click", (e) => {
  const btn = e.target.closest("[data-copy]");
  if (btn) {
    const field = btn.parentElement.querySelector("input, textarea");
    if (field) copyText(field.value, btn);
    return;
  }
  const codeBtn = e.target.closest("[data-copy-code]");
  if (codeBtn) {
    const code = codeBtn.parentElement.querySelector("pre");
    if (code) copyText(code.innerText, codeBtn);
  }
});

// Tabs: [data-tabs] containing [data-tab] buttons and [data-panel] panels.
document.querySelectorAll("[data-tabs]").forEach((root) => {
  const tabs = [...root.querySelectorAll("[data-tab]")];
  const panels = [...root.querySelectorAll("[data-panel]")];
  if (!tabs.length) return;
  const select = (name) => {
    tabs.forEach((t) => t.setAttribute("aria-selected", String(t.dataset.tab === name)));
    panels.forEach((p) => (p.hidden = p.dataset.panel !== name));
  };
  tabs.forEach((t) => t.addEventListener("click", () => select(t.dataset.tab)));
  select(tabs[0].dataset.tab);
});
