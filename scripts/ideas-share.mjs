#!/usr/bin/env node
// Native share helper for desktops without a Web Share Target: it opens the
// Ideas capture page in the default browser with the text/link prefilled.
// It transfers no media and stores no credentials; the capture page uses the
// session of the account already signed in in that browser.
import { spawn } from "node:child_process";
import { pathToFileURL } from "node:url";

export function buildCaptureURL(baseUrl, { title = "", text = "", url = "" } = {}) {
  const base = String(baseUrl || "").trim().replace(/\/+$/, "");
  let parsed;
  try {
    parsed = new URL(base);
  } catch {
    throw new Error("Bitte eine gültige http(s)-Adresse angeben.");
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("Bitte eine gültige http(s)-Adresse angeben.");
  }
  const params = new URLSearchParams();
  if (title) params.set("title", title);
  if (text) params.set("text", text);
  if (url) params.set("url", url);
  const query = params.toString();
  return query ? `${base}/capture?${query}` : `${base}/capture`;
}

export function parseArgs(argv) {
  const out = { title: "", text: "", url: "", print: false, help: false, base: process.env.IDEAS_BASE_URL || "" };
  const positional = [];
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    switch (arg) {
      case "--base":
        out.base = argv[++i] || "";
        break;
      case "--title":
        out.title = argv[++i] || "";
        break;
      case "--text":
        out.text = argv[++i] || "";
        break;
      case "--url":
        out.url = argv[++i] || "";
        break;
      case "--print":
        out.print = true;
        break;
      case "--help":
      case "-h":
        out.help = true;
        break;
      case "--file":
        throw new Error("Dateien werden nicht übertragen; nur Text, Titel und Link.");
      default:
        if (arg.startsWith("-")) throw new Error(`Unbekannte Option: ${arg}`);
        positional.push(arg);
    }
  }
  if (positional.length > 0 && !out.text) out.text = positional[0];
  if (positional.length > 1 && !out.url) out.url = positional[1];
  return out;
}

export function openCommand(platform = process.platform) {
  if (platform === "darwin") return { command: "open", args: [] };
  if (platform === "win32") return { command: "cmd", args: ["/c", "start", ""] };
  return { command: "xdg-open", args: [] };
}

const USAGE = `Ideen von der Kommandozeile erfassen

Aufruf:
  ideas-share [--base URL] [--title T] [--text T] [--url U] [--print] [TEXT] [LINK]

Die Adresse kommt aus --base oder IDEAS_BASE_URL. Ohne --print wird die
Erfassungsseite im Standardbrowser geöffnet; dort speichert das angemeldete
Konto. Übertragen werden nur Text, Titel und Link, keine Dateien.`;

async function main() {
  const args = parseArgs(process.argv.slice(2));
  if (args.help) {
    console.log(USAGE);
    return;
  }
  if (!args.base) {
    console.error("IDEAS_BASE_URL oder --base fehlt.\n\n" + USAGE);
    process.exitCode = 2;
    return;
  }
  const target = buildCaptureURL(args.base, args);
  if (args.print || !process.stdout.isTTY && process.env.IDEAS_SHARE_OPEN !== "1") {
    console.log(target);
    return;
  }
  const { command, args: baseArgs } = openCommand();
  const child = spawn(command, [...baseArgs, target], { stdio: "ignore", detached: true });
  child.unref();
}

const invokedDirectly = process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href;
if (invokedDirectly) {
  main().catch((err) => {
    console.error(err.message);
    process.exitCode = 1;
  });
}
