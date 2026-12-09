const IS_EN = (document.documentElement.lang || "").toLowerCase().startsWith("en");

function fallbackCopy(value) {
  const area = document.createElement("textarea");
  area.value = value;
  area.setAttribute("readonly", "");
  area.style.position = "fixed";
  area.style.left = "-9999px";
  document.body.appendChild(area);
  area.select();
  let copied = false;
  try {
    copied = document.execCommand("copy");
  } catch (_) {
    copied = false;
  }
  area.remove();
  return copied;
}

// Provide a fallback where navigator.clipboard is unavailable.
async function copyValue(value) {
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(value);
      return true;
    } catch (_) {
      return fallbackCopy(value);
    }
  }
  return fallbackCopy(value);
}

function announce(text) {
  const region = document.getElementById("live-announcer");
  if (!region) return;
  region.textContent = "";
  window.requestAnimationFrame(() => {
    region.textContent = text;
  });
}

/* Scroll-edge elevation on the frosted sticky header (Apple Liquid Glass). */
(function () {
  const header = document.querySelector(".site-header");
  if (!header) return;
  let ticking = false;
  function update() {
    header.classList.toggle("is-scrolled", window.scrollY > 4);
    ticking = false;
  }
  window.addEventListener("scroll", () => {
    if (!ticking) {
      ticking = true;
      window.requestAnimationFrame(update);
    }
  }, { passive: true });
  update();
})();

/* Unified copy handler: supports inputs, pre/code blocks, and #id or bare id. */
document.querySelectorAll("[data-copy-target]").forEach((button) => {
  button.addEventListener("click", async () => {
    const rawTarget = (button.dataset.copyTarget || "").replace(/^#/, "");
    const target = rawTarget ? document.getElementById(rawTarget) : null;
    const text = target
      ? (typeof target.value === "string" ? target.value : (target.textContent || "").trim())
      : "";
    const copied = text ? await copyValue(text) : false;

    const hintEl = button.querySelector("[data-copy-hint]");
    const labelTarget = hintEl || button;
    const original = button.dataset.copyOrig || labelTarget.textContent;
    button.dataset.copyOrig = original;
    const origTitle = button.dataset.copyOrigTitle !== undefined
      ? button.dataset.copyOrigTitle
      : button.title;
    button.dataset.copyOrigTitle = origTitle;

    if (button._copyTimer) window.clearTimeout(button._copyTimer);

    labelTarget.textContent = copied ? (IS_EN ? "Copied" : "已复制") : (IS_EN ? "Failed" : "失败");
    button.classList.toggle("is-copied", copied);
    button.title = copied ? (IS_EN ? "Copied" : "已复制") : (IS_EN ? "Copy failed" : "复制失败，请手动选中");
    if (!hintEl) button.setAttribute("aria-label", button.title);
    announce(copied ? (IS_EN ? "Copied to clipboard" : "已复制到剪贴板") : (IS_EN ? "Copy failed" : "复制失败，请手动选中"));

    button._copyTimer = window.setTimeout(() => {
      labelTarget.textContent = original;
      button.classList.remove("is-copied");
      button.title = origTitle;
      if (!hintEl && origTitle) button.setAttribute("aria-label", origTitle);
    }, 1800);
  });
});

/* CSP-safe select-all for read-only export parameter inputs. */
document.querySelectorAll("[data-select-on-click]").forEach((input) => {
  input.addEventListener("click", () => {
    if (typeof input.select === "function") input.select();
  });
});

document.querySelectorAll(".howto-devices > .platform-block").forEach((platform) => {
  platform.addEventListener("toggle", () => {
    if (!platform.open) return;
    document.querySelectorAll(".howto-devices > .platform-block").forEach((other) => {
      if (other !== platform) other.open = false;
    });
  });
});

/* Expand and collapse connection details. */
document.querySelectorAll("[data-toggle-target]").forEach((button) => {
  const original = button.textContent.trim();
  const alt = button.dataset.toggleAlt || original;
  button.setAttribute("aria-controls", button.dataset.toggleTarget);
  button.setAttribute("aria-expanded", "false");
  button.addEventListener("click", () => {
    const panel = document.getElementById(button.dataset.toggleTarget);
    if (!panel) return;
    panel.hidden = !panel.hidden;
    button.textContent = panel.hidden ? original : alt;
    button.setAttribute("aria-expanded", panel.hidden ? "false" : "true");
  });
});

document.querySelectorAll("[data-password-toggle]").forEach((button) => {
  button.setAttribute("aria-pressed", "false");
  button.addEventListener("click", () => {
    const input = document.getElementById(button.dataset.passwordToggle);
    if (!input) return;
    const showing = input.type === "password";
    input.type = showing ? "text" : "password";
    button.textContent = showing ? (IS_EN ? "Hide" : "隐藏") : (IS_EN ? "Show" : "显示");
    button.setAttribute("aria-pressed", showing ? "true" : "false");
  });
});

/* 中转落地：只显示当前协议用得到的字段。
   VLESS 和 Hysteria2 的字段互不通用，全显示会让人不知道该填哪几个。 */
(function () {
  const select = document.getElementById("uplink-type");
  if (!select) return;
  const fields = Array.from(document.querySelectorAll("[data-uplink-for]"));
  if (!fields.length) return;

  function apply() {
    const kind = select.value;
    fields.forEach((field) => {
      // 没选协议（关闭）时全部收起，避免误填。
      field.hidden = !kind || field.dataset.uplinkFor !== kind;
    });
  }

  select.addEventListener("change", apply);
  apply();
})();

document.querySelectorAll("form[data-confirm], form[data-wait-form]").forEach((form) => {
  form.addEventListener("submit", (event) => {
    if (form.dataset.confirm && !window.confirm(form.dataset.confirm)) {
      event.preventDefault();
      return;
    }
    if (!form.hasAttribute("data-wait-form")) return;
    const button = form.querySelector("button[type='submit']");
    if (!button) return;
    button.disabled = true;
    button.textContent = button.dataset.waitText || "正在处理…";
  });
});

/* Persist the dismissed state of the first-run guide. */
(function () {
  const modal = document.getElementById("guide-modal");
  if (!modal) return;
  const dialog = modal.querySelector('[role="dialog"]');
  const DISMISS_KEY = "guide_dismissed";
  let returnFocus = null;

  function showStep(step) {
    modal.querySelectorAll("[data-guide-step]").forEach((section) => {
      section.hidden = Number(section.dataset.guideStep) !== step;
    });
    modal.querySelectorAll("[data-step-dot]").forEach((dot) => {
      const n = Number(dot.dataset.stepDot);
      dot.classList.toggle("on", n === step);
      dot.classList.toggle("done", n < step);
      if (n === step) dot.setAttribute("aria-current", "step");
      else dot.removeAttribute("aria-current");
    });
    dialog.setAttribute("aria-labelledby", step === 1 ? "guide-title" : "guide-title-" + step);
  }

  function open(step) {
    returnFocus = document.activeElement;
    showStep(step);
    modal.hidden = false;
    modal.removeAttribute("aria-hidden");
    document.body.classList.add("modal-open");
    const field = modal.querySelector('[data-guide-step="1"]:not([hidden]) input[name="name"]');
    if (field) field.focus();
  }

  function close() {
    modal.hidden = true;
    modal.setAttribute("aria-hidden", "true");
    document.body.classList.remove("modal-open");
    try {
      window.localStorage.setItem(DISMISS_KEY, "1");
    } catch (_) {
      /* localStorage may be unavailable in private browsing. */
    }
    if (returnFocus && typeof returnFocus.focus === "function") returnFocus.focus();
  }

  modal.querySelectorAll("[data-guide-close]").forEach((b) => b.addEventListener("click", close));
  modal.querySelectorAll("[data-guide-next]").forEach((b) => {
    b.addEventListener("click", () => showStep(Number(b.dataset.guideNext)));
  });
  // Close on backdrop clicks, not clicks inside the dialog.
  modal.addEventListener("click", (event) => {
    if (event.target === modal) close();
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && !modal.hidden) close();
    if (event.key === "Tab" && !modal.hidden) {
      const focusable = Array.from(dialog.querySelectorAll(
        'a[href], button:not([disabled]), input:not([disabled]), textarea:not([disabled])'
      )).filter((item) => !item.closest('[hidden]'));
      if (!focusable.length) return;
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault(); last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault(); first.focus();
      }
    }
  });
  document.querySelectorAll("[data-guide-open]").forEach((b) => {
    b.addEventListener("click", () => open(1));
  });

  const step = Number(modal.dataset.openStep || 0);
  let dismissed = false;
  try {
    dismissed = window.localStorage.getItem(DISMISS_KEY) === "1";
  } catch (_) {
    dismissed = false;
  }
  // Keep the guide open when returning from the add-user flow; the server marks
  // the very first dashboard visit so the guide opens even on a reused browser.
  const first = modal.dataset.first === "1";
  if (step === 2 || (step === 1 && (first || !dismissed))) open(step);
})();

/* Follow a panel update until it reports a final state. */
(function () {
  const box = document.getElementById("update-progress");
  if (!box) return;
  const title = box.querySelector("[data-update-title]");
  const message = box.querySelector("[data-update-message]");
  const hint = box.querySelector("[data-update-hint]");
  const back = box.querySelector("[data-update-done]");
  const titles = { done: "更新完成", latest: "已经是最新版本", failed: "更新没有完成" };
  const deadline = Date.now() + 20 * 60 * 1000;
  function finish(heading, text) {
    title.textContent = heading;
    message.textContent = text;
    hint.hidden = true;
    back.hidden = false;
  }
  async function poll() {
    try {
      const response = await fetch(box.dataset.statusUrl, { cache: "no-store", credentials: "same-origin" });
      if (response.ok) {
        const status = await response.json();
        if (status.message) message.textContent = status.message;
        if (titles[status.state]) return finish(titles[status.state], status.message || "");
      }
    } catch (_) {
      /* The panel is restarting during the update. */
    }
    if (Date.now() > deadline) {
      return finish("更新没有完成", "等了 20 分钟仍没有结果。请稍后打开设置页查看，或 SSH 运行 nodepanel update 查看原因。");
    }
    setTimeout(poll, 5000);
  }
  setTimeout(poll, 3000);
})();

/* v2.2: Users instant search & Apple segmented status filter (zero server round-trip). */
(function () {
  const bar = document.querySelector("[data-user-filter-bar]");
  if (!bar) return;
  const searchInput = document.getElementById("user-search");
  const buttons = Array.from(bar.querySelectorAll(".seg-btn"));
  const cards = Array.from(document.querySelectorAll(".user-card"));
  const countEl = document.getElementById("user-visible-count");
  const emptyEl = document.getElementById("user-filter-empty");
  let activeFilter = "all";

  function applyFilter() {
    const q = (searchInput ? searchInput.value : "").trim().toLowerCase();
    let visible = 0;
    cards.forEach((card) => {
      const name = (card.dataset.userName || "").toLowerCase();
      const note = (card.dataset.userNote || "").toLowerCase();
      const state = card.dataset.userState || "";
      const expiring = card.dataset.userExpiring === "1";

      const matchQuery = !q || name.includes(q) || note.includes(q);
      let matchTab = true;
      if (activeFilter === "online") matchTab = state === "online";
      else if (activeFilter === "paused") matchTab = state === "paused";
      else if (activeFilter === "expiring") matchTab = expiring;

      const show = matchQuery && matchTab;
      card.hidden = !show;
      if (show) visible++;
    });
    if (countEl) countEl.textContent = String(visible);
    if (emptyEl) emptyEl.hidden = visible > 0 || cards.length === 0;
  }

  if (searchInput) {
    searchInput.addEventListener("input", applyFilter);
  }
  buttons.forEach((btn) => {
    btn.addEventListener("click", () => {
      activeFilter = btn.dataset.filter || "all";
      buttons.forEach((b) => {
        const on = b === btn;
        b.classList.toggle("active", on);
        b.setAttribute("aria-selected", on ? "true" : "false");
      });
      applyFilter();
    });
  });
})();

/* v2.2: Dashboard one-click connectivity & SNI latency health check. */
(function () {
  const btn = document.querySelector("[data-health-check]");
  const box = document.getElementById("health-result");
  if (!btn || !box) return;

  btn.addEventListener("click", async () => {
    if (btn.dataset.demoHealth === "1") return;
    const orig = btn.textContent;
    btn.disabled = true;
    btn.textContent = IS_EN ? "Checking…" : "正在检测…";
    try {
      const body = new URLSearchParams({ csrf_token: btn.dataset.csrf || "" });
      const res = await fetch("/api/health-check", {
        method: "POST",
        headers: { "Content-Type": "application/x-www-form-urlencoded" },
        body: body.toString(),
        credentials: "same-origin",
      });
      if (!res.ok) throw new Error("HTTP " + res.status);
      const data = await res.json();
      box.textContent = "";
      const items = [
        {
          ok: !!data.running,
          text: data.running ? (IS_EN ? "Core running" : "内核运行正常") : (IS_EN ? "Core stopped" : "内核未运行"),
        },
        {
          ok: !!data.sni_ok,
          text: data.sni_ok
            ? (IS_EN ? "SNI " + data.sni_host + " reachable (" + data.sni_ms + " ms)" : "伪装域名 " + data.sni_host + " 可达（" + data.sni_ms + " ms）")
            : (IS_EN ? "SNI " + data.sni_host + " handshake failed" : "伪装域名 " + data.sni_host + " 握手失败"),
        },
        {
          ok: !!data.egress_ok,
          text: data.egress_ok ? (IS_EN ? "Egress reachable" : "出网策略可达") : (IS_EN ? "Upstream egress unreachable" : "上游代理/落地机不可达"),
        },
      ];
      if (data.cert_has_info) {
        items.push({
          ok: data.cert_days > 7,
          text: IS_EN ? "HTTPS cert valid for " + data.cert_days + " days" : "HTTPS 证书剩余 " + data.cert_days + " 天",
        });
      }
      items.forEach((it) => {
        const span = document.createElement("span");
        span.className = "health-chip " + (it.ok ? "ok" : "bad");
        span.textContent = (it.ok ? "● " : "▲ ") + it.text;
        box.appendChild(span);
      });
      box.hidden = false;
      announce(IS_EN ? "Health check complete" : "节点连通性自检已完成");
    } catch (_) {
      box.textContent = IS_EN ? "Health check failed. Please retry." : "自检请求失败，请稍后重试。";
      box.hidden = false;
    } finally {
      btn.disabled = false;
      btn.textContent = orig;
    }
  });
})();

/* v2.2: Lightweight silent dashboard refresh every 20s while tab is visible. */
(function () {
  const grid = document.querySelector("[data-live-overview]");
  if (!grid || grid.dataset.demoStatic === "1") return;

  async function refresh() {
    if (document.visibilityState !== "visible") return;
    try {
      const res = await fetch("/api/overview", { cache: "no-store", credentials: "same-origin" });
      if (!res.ok) return;
      const d = await res.json();
      const setTxt = (sel, val) => {
        const el = document.querySelector(sel);
        if (el && val !== undefined) el.textContent = String(val);
      };
      setTxt("[data-live-clients]", d.client_count);
      setTxt("[data-live-active]", d.active_count + (IS_EN ? " active" : " 个可用"));
      setTxt("[data-live-recent]", d.recent_count);
      setTxt("[data-live-traffic]", d.traffic_total);
      setTxt("[data-live-traffic-sub]", "↑ " + d.traffic_uplink + " · ↓ " + d.traffic_downlink);
      if (Array.isArray(d.clients)) {
        d.clients.forEach((c) => {
          const row = document.querySelector('[data-live-row="' + CSS.escape(c.name) + '"]');
          if (!row) return;
          const trEl = row.querySelector("[data-live-user-traffic]");
          if (trEl) trEl.textContent = c.traffic || "—";
          const seenEl = row.querySelector("[data-live-seen]");
          if (seenEl) seenEl.textContent = c.last_seen || "—";
          const statusCell = row.querySelector("[data-live-status]");
          if (statusCell) {
            statusCell.textContent = "";
            const badge = document.createElement("span");
            if (!c.enabled) {
              badge.className = "badge muted";
              badge.textContent = IS_EN ? "Paused" : "已暂停";
            } else if (c.online) {
              badge.className = "badge ok";
              badge.textContent = IS_EN ? "Online" : "在线";
            } else {
              badge.className = "badge";
              badge.textContent = IS_EN ? "Active" : "可用";
            }
            statusCell.appendChild(badge);
          }
        });
      }
    } catch (_) {
      /* Silent background polling: ignore transient network errors. */
    }
  }

  window.setInterval(refresh, 20000);
})();
