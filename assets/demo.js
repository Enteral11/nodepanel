/* Static demo interaction handler for NodePanel v2.2.0 GitHub Pages preview */
(function () {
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

  // Simulated connectivity health check on Dashboard
  const hcBtn = document.querySelector("[data-demo-health='1']");
  const hcBox = document.getElementById("health-result");
  if (hcBtn && hcBox) {
    hcBtn.addEventListener("click", () => {
      hcBox.textContent = "";
      [
        "● 内核运行正常",
        "● 伪装域名 www.example-cdn.com 可达（38 ms）",
        "● 出网策略可达",
        "● HTTPS 证书剩余 84 天",
      ].forEach((t) => {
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
      showDemoNotice("在线演示模式：已模拟导出 WAL 安全热备份快照（nodepanel-backup.db）。");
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
      if (action === "/repair") {
        showDemoNotice("在线演示模式：配置校验通过，服务运行正常。");
        return;
      }
      if (action === "/users/add") {
        const input = form.querySelector("input[name='name']");
        const name = (input?.value || "").trim() || "new_user";
        if (input) input.value = "";
        showDemoNotice("在线演示模式：已模拟添加用户「" + name + "」及其备注、配额与自动清零周期。");
        return;
      }
      if (action.endsWith("/limits")) {
        showDemoNotice("在线演示模式：配额、备注与每月自动清零周期已模拟保存。");
        return;
      }
      if (action.endsWith("/reset-traffic")) {
        showDemoNotice("在线演示模式：该用户已用流量已模拟清零。");
        return;
      }
      if (action === "/egress") {
        showDemoNotice("在线演示模式：出网策略已模拟保存并生效。");
        return;
      }
      if (action.startsWith("/settings/totp")) {
        showDemoNotice("在线演示模式：两步验证（TOTP 2FA）配置流程在真实部署环境下可用（含二维码与 8 个一次性恢复码）。");
        return;
      }
      if (action === "/settings/notify") {
        showDemoNotice("在线演示模式：Telegram / Webhook 告警规则已模拟保存并测试发送。");
        return;
      }
      if (action === "/settings/restore") {
        showDemoNotice("在线演示模式：备份文件校验通过并已模拟恢复数据库。");
        return;
      }
      if (action === "/settings/update") {
        showDemoNotice("在线演示模式：当前已是最新版本 v2.2.0 (Go)。");
        return;
      }
      showDemoNotice("在线演示模式：操作已模拟提交（演示站不修改真实服务器状态）。");
    });
  });
})();
