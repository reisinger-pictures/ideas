import test from "node:test";
import assert from "node:assert/strict";

import { captureURL, normalizeBaseUrl } from "./lib.js";

test("normalizeBaseUrl keeps http(s) origins and trims trailing slashes", () => {
  assert.equal(normalizeBaseUrl(" https://ideas.example.org/ "), "https://ideas.example.org");
  assert.equal(normalizeBaseUrl("http://127.0.0.1:8081/base/?x=1#frag"), "http://127.0.0.1:8081/base");
});

test("normalizeBaseUrl rejects empty and non-http values", () => {
  for (const value of ["", "   ", "ideas.example.org", "ftp://ideas.example.org", "javascript:alert(1)"]) {
    assert.equal(normalizeBaseUrl(value), "", value);
  }
});

test("captureURL encodes text, title and link for the capture page", () => {
  const url = captureURL("https://ideas.example.org/", {
    title: "Strand & Meer",
    text: "Zeile eins\nZeile zwei",
    url: "https://example.org/bild?a=1",
  });
  assert.equal(
    url,
    "https://ideas.example.org/capture?title=Strand+%26+Meer&text=Zeile+eins%0AZeile+zwei&url=https%3A%2F%2Fexample.org%2Fbild%3Fa%3D1",
  );
});

test("captureURL without fields stays a plain capture link", () => {
  assert.equal(captureURL("https://ideas.example.org", {}), "https://ideas.example.org/capture");
  assert.throws(() => captureURL("", {}), /invalid base URL/);
});
