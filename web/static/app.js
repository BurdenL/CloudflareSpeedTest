const byId = (id) => document.getElementById(id);
const form = byId("test-form");
const labels = {
  idle: "等待开始测速",
  running: "测速进行中…",
  stopping: "正在停止…",
  cancelled: "已停止测速",
  failed: "测速失败，请查看启动服务的终端",
};
let requestPending = false;
let generation = 0;

function showError(message) {
  byId("error").textContent = message;
  byId("error").hidden = !message;
}

async function refresh() {
  const current = generation;
  if (requestPending) return;
  try {
    const response = await fetch("/api/status");
    if (!response.ok) throw new Error("无法读取测速状态");
    const { state, rows, count } = await response.json();
    if (current !== generation) return;
    const busy = state === "running" || state === "stopping";
    byId("config").disabled = busy;
    byId("start").disabled = busy;
    byId("stop").hidden = !busy;
    byId("stop").disabled = state === "stopping";
    byId("download").hidden = count === 0;
    byId("status").textContent = state === "complete"
      ? (count ? `测速完成，共 ${count} 条结果` : "测速完成，没有符合条件的结果")
      : labels[state];
    byId("results").hidden = count === 0;
    const tbody = byId("rows");
    tbody.replaceChildren();
    for (const row of rows ?? []) {
      const tr = tbody.insertRow();
      row.forEach((value, index) => {
        const units = {4: " ms", 5: " MB/s"};
        tr.insertCell().textContent = value + (units[index] ?? "");
      });
    }
    if (count > 100) byId("status").textContent += "，显示前 100 条";
  } catch {
    if (current === generation) byId("status").textContent = "本地服务连接中断，正在重试…";
  }
}

async function post(action, body) {
  if (requestPending) return;
  generation++;
  requestPending = true;
  byId("start").disabled = true;
  byId("stop").disabled = true;
  showError("");
  try {
    const response = await fetch("/api/" + action, {
      method: "POST",
      headers: {"X-CFST-Web": "1"},
      body,
    });
    if (!response.ok) throw new Error((await response.text()).trim());
  } catch (error) {
    showError(error.message);
  } finally {
    requestPending = false;
    await refresh();
  }
}

byId("source").addEventListener("change", () => {
  const custom = byId("source").value === "custom";
  byId("custom").hidden = !custom;
  byId("ip").required = custom;
});
byId("mode").addEventListener("change", () => {
  byId("http-options").hidden = byId("mode").value !== "http";
});
form.addEventListener("submit", (event) => {
  event.preventDefault();
  post("start", new URLSearchParams(new FormData(form)));
});
byId("stop").addEventListener("click", () => post("stop"));
async function poll() {
  await refresh();
  setTimeout(poll, 1000);
}
poll();
