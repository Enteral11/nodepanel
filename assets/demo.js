/* Bilingual static demo interaction handler for NodePanel v2.3.0 GitHub Pages preview */
(function () {
  const isEN = (document.documentElement.lang || "").toLowerCase().startsWith("en");
  const params = new URLSearchParams(window.location.search);
  const openName = params.get("open");
  if (openName) {
    document.querySelectorAll(".user-card").forEach((card) => {
      const nameEl = card.querySelector(".user-name");
      if (nameEl && nameEl.textContent.trim().startsWith(openName)) {
        card.open = true;
      }
    });
  }

  function showDemoNotice(text) {
    const main = document.querySelector(".page-shell") || document.querySelector(".login-form") || document.body;
    let el = document.getElementById("demo-toast-notice");
    if (!el) {
      el = document.createElement("div");
      el.id = "demo-toast-notice";
      el.className = "notice success";
      el.setAttribute("role", "status");
      main.prepend(el);
    }
    el.textContent = text;
    el.scrollIntoView({ behavior: "smooth", block: "nearest" });
  }

  const hcBtn = document.querySelector("[data-demo-health='1']");
  const hcBox = document.getElementById("health-result");
  if (hcBtn && hcBox) {
    hcBtn.addEventListener("click", () => {
      hcBox.textContent = "";
      const items = isEN
        ? ["● Core running", "● SNI www.example-cdn.com reachable (38 ms)", "● Egress reachable", "● HTTPS cert valid for 84 days"]
        : ["● 内核运行正常", "● 伪装域名 www.example-cdn.com 可达（38 ms）", "● 出网策略可达", "● HTTPS 证书剩余 84 天"];
      items.forEach((t) => {
        const s = document.createElement("span");
        s.className = "health-chip ok";
        s.textContent = t;
        hcBox.appendChild(s);
      });
      hcBox.hidden = false;
    });
  }

  document.querySelectorAll("[data-demo-backup='1']").forEach((a) => {
    a.addEventListener("click", (e) => {
      e.preventDefault();
      showDemoNotice(isEN
        ? "Live Demo: Simulated WAL-safe SQLite backup export (nodepanel-backup.db)."
        : "在线演示模式：已模拟导出 WAL 安全热备份快照（nodepanel-backup.db）。");
    });
  });

  document.querySelectorAll("form").forEach((form) => {
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      const action = form.getAttribute("action") || "";
      const btn = form.querySelector("button[type='submit']");
      if (btn) btn.disabled = false;

      if (action === "/logout" || action === "/settings/logout-all") {
        window.location.href = "./login.html";
        return;
      }
      if (action.startsWith("/login")) {
        window.location.href = "./index.html";
        return;
      }
      if (action.startsWith("/guide")) {
        window.location.href = "./howto.html";
        return;
      }
      if (action === "/settings/export-uplink") {
        window.location.href = "./uplink-export.html";
        return;
      }
      if (action === "/settings/update") {
        showDemoNotice(isEN ? "Live Demo: Already up to date (v2.3.0 Go)." : "在线演示模式：当前已是最新版本 v2.3.0 (Go)。");
        return;
      }
      showDemoNotice(isEN
        ? "Live Demo: Action simulated (static preview does not modify a real server)."
        : "在线演示模式：操作已模拟提交（演示站不修改真实服务器状态）。");
    });
  });
})();
