import { normalizeBaseUrl } from "./lib.js";

const input = document.getElementById("base");
const status = document.getElementById("status");

async function init() {
  const stored = await chrome.storage.local.get("ideasBaseUrl");
  input.value = stored.ideasBaseUrl || "";
}

document.getElementById("save").addEventListener("click", async () => {
  const base = normalizeBaseUrl(input.value);
  if (!base) {
    status.textContent = "Bitte eine gültige http(s)-Adresse eingeben.";
    return;
  }
  await chrome.storage.local.set({ ideasBaseUrl: base });
  input.value = base;
  status.textContent = "Gespeichert.";
});

init();
