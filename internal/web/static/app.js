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
// Groups can be nested (code tabs inside guide tabs), so each group only
// controls the buttons/panels whose nearest [data-tabs] ancestor is itself.
// With [data-hash], the selected tab follows the URL hash (#api).
document.querySelectorAll("[data-tabs]").forEach((root) => {
  const own = (sel) => [...root.querySelectorAll(sel)].filter((el) => el.closest("[data-tabs]") === root);
  const tabs = own("[data-tab]");
  const panels = own("[data-panel]");
  if (!tabs.length) return;
  const useHash = root.hasAttribute("data-hash");
  const names = tabs.map((t) => t.dataset.tab);
  const select = (name, focus) => {
    tabs.forEach((t) => {
      const on = t.dataset.tab === name;
      t.setAttribute("aria-selected", String(on));
      t.tabIndex = on ? 0 : -1;
      if (on && focus) t.focus();
    });
    panels.forEach((p) => (p.hidden = p.dataset.panel !== name));
  };
  tabs.forEach((t, i) => {
    t.addEventListener("click", () => {
      select(t.dataset.tab);
      if (useHash) history.replaceState(null, "", "#" + t.dataset.tab);
    });
    t.addEventListener("keydown", (e) => {
      const d = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
      if (!d) return;
      e.preventDefault();
      tabs[(i + d + tabs.length) % tabs.length].click();
      tabs[(i + d + tabs.length) % tabs.length].focus();
    });
  });
  const fromHash = () => {
    const h = location.hash.slice(1);
    return useHash && names.includes(h) ? h : null;
  };
  select(fromHash() || names[0]);
  if (useHash) window.addEventListener("hashchange", () => { const h = fromHash(); if (h) select(h); });
});
