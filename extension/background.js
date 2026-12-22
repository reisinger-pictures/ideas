// Context menus open the Ideas capture page with the selected text, the link
// or the current page. No host permission is requested: the extension never
// reads the page, the cookies or the media, it only opens a tab.
import { captureURL, normalizeBaseUrl } from "./lib.js";

const MENUS = [
  { id: "ideas-selection", title: "Auswahl in Ideas erfassen", contexts: ["selection"] },
  { id: "ideas-link", title: "Link in Ideas erfassen", contexts: ["link"] },
  { id: "ideas-page", title: "Seite in Ideas erfassen", contexts: ["page"] },
];

chrome.runtime.onInstalled.addListener(() => {
  chrome.contextMenus.removeAll(() => {
    for (const menu of MENUS) {
      chrome.contextMenus.create(menu);
    }
  });
});

chrome.action.onClicked.addListener(() => {
  chrome.runtime.openOptionsPage();
});

chrome.contextMenus.onClicked.addListener(async (info) => {
  const stored = await chrome.storage.local.get("ideasBaseUrl");
  const base = normalizeBaseUrl(stored.ideasBaseUrl || "");
  if (!base) {
    chrome.runtime.openOptionsPage();
    return;
  }
  const payload = {
    title: info.selectionText ? "" : info.linkText || "",
    text: info.selectionText || "",
    url: info.linkUrl || info.pageUrl || "",
  };
  await chrome.tabs.create({ url: captureURL(base, payload) });
});
