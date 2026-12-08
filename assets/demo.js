/* Static demo interaction handler for GitHub Pages preview */
(function () {
  // Auto-open user card if ?open=name is present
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

  document.querySelectorAll("form").forEach((form) => {
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      const action = form.getAttribute("action") || "";
      const btn = form.querySelector("button[type='submit']");
      if (btn) {
        btn.disabled = false;
      }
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
        showDemoNotice("在线演示模式：已模拟添加用户「" + name + "」（演示站不写入真实服务器）。");
        return;
      }
      if (action === "/settings/update") {
        if (window.location.pathname.endsWith("egress.html")) {
          showDemoNotice("在线演示模式：出网策略已模拟保存（演示站不会修改真实配置）。");
        } else {
          showDemoNotice("在线演示模式：当前已是最新版本 v1.0.9。");
        }
        return;
      }
      showDemoNotice("在线演示模式：操作已模拟提交（演示站不修改真实服务器状态）。");
    });
  });
})();
