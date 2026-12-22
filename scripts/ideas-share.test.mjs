import test from "node:test";
import assert from "node:assert/strict";

import { buildCaptureURL, openCommand, parseArgs } from "./ideas-share.mjs";

test("buildCaptureURL encodes text and link", () => {
  const url = buildCaptureURL("https://ideas.example.org/", { text: "Hallo Welt", url: "https://example.org/a?b=1" });
  assert.equal(url, "https://ideas.example.org/capture?text=Hallo+Welt&url=https%3A%2F%2Fexample.org%2Fa%3Fb%3D1");
});

test("buildCaptureURL rejects a non-http base", () => {
  assert.throws(() => buildCaptureURL("", {}), /http/);
  assert.throws(() => buildCaptureURL("file:///tmp/x", {}), /http/);
});

test("parseArgs reads flags and positionals", () => {
  const args = parseArgs(["--base", "https://ideas.example.org", "--title", "Titel", "Text", "https://example.org"]);
  assert.equal(args.base, "https://ideas.example.org");
  assert.equal(args.title, "Titel");
  assert.equal(args.text, "Text");
  assert.equal(args.url, "https://example.org");
  assert.equal(args.print, false);
});

test("parseArgs refuses files: no media is transferred", () => {
  assert.throws(() => parseArgs(["--file", "privat.jpg"]), /Dateien/);
});

test("openCommand knows the desktop platforms", () => {
  assert.equal(openCommand("darwin").command, "open");
  assert.equal(openCommand("linux").command, "xdg-open");
  assert.equal(openCommand("win32").command, "cmd");
});
