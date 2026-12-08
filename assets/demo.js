/* Static demo interaction handler for NodePanel v2.1.0 GitHub Pages preview */
(function () {
  const params = new URLSearchParams(window.location.search);
  const openName = params.get("open");
  if (openName) {
    document.querySelectorAll(".user-card").forEach((card) => {
      const nameEl = card.querySelector(".user-name");
      if (nameEl && nameEl.textContent.trim() === openName) {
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

      if (action === "/logout") {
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
        showDemoNotice("在线演示模式：已模拟添加用户「" + name + "」及其流量配额/有效期。");
        return;
      }
      if (action.endsWith("/limits")) {
        showDemoNotice("在线演示模式：流量配额与到期日期已模拟更新（超限后将自动暂停）。");
        return;
      }
      if (action === "/egress") {
        showDemoNotice("在线演示模式：出网策略已模拟保存并生效（演示站不修改真实配置）。");
        return;
      }
      if (action === "/settings/restore") {
        showDemoNotice("在线演示模式：备份文件校验通过并已模拟恢复数据库。");
        return;
      }
      if (action === "/settings/update") {
        showDemoNotice("在线演示模式：当前已是最新版本 v2.1.0 (Go)。");
        return;
      }
      showDemoNotice("在线演示模式：操作已模拟提交（演示站不修改真实服务器状态）。");
    });
  });
})();
