package api

const sharedCSS = `
:root { color-scheme: light dark; --bg: #faf8f5; --fg: #1d1b19; --muted: #6b6560; --card: #ffffff; --line: #e6e0d8; --danger: #8c1d18; }
@media (prefers-color-scheme: dark) {
  :root { --bg: #171614; --fg: #f2eeE8; --muted: #a8a29a; --card: #211f1c; --line: #35312c; --danger: #ffb4ab; }
}
* { box-sizing: border-box; }
html, body { margin: 0; padding: 0; }
body { background: var(--bg); color: var(--fg); font: 16px/1.55 system-ui, -apple-system, "Segoe UI", sans-serif; }
main { width: 100%; max-width: 880px; margin: 0 auto; padding: 24px 16px 64px; }
header h1 { font-size: clamp(1.5rem, 4vw, 2.2rem); margin: 0 0 4px; }
header .meta { color: var(--muted); margin: 0 0 28px; font-size: 0.9rem; }
section { margin: 0 0 32px; }
section h2 { font-size: 1.15rem; margin: 0 0 12px; border-bottom: 1px solid var(--line); padding-bottom: 6px; }
figure { margin: 0 0 18px; background: var(--card); border: 1px solid var(--line); border-radius: 10px; overflow: hidden; }
figure img { display: block; width: 100%; height: auto; }
figcaption { padding: 10px 12px; color: var(--muted); font-size: 0.92rem; }
p.text { margin: 0 0 14px; white-space: pre-wrap; }
p.intro { margin: 0 0 28px; white-space: pre-wrap; }
p.outro { margin: 32px 0 0; white-space: pre-wrap; }
/* The board template decides how many pictures share a row. Text and
   headings always span the full width; each figure keeps its own cell. */
body.template-pairs section,
body.template-quiet section { display: grid; gap: 0 16px; align-items: start; }
body.template-pairs section { grid-template-columns: repeat(2, minmax(0, 1fr)); }
body.template-quiet section { grid-template-columns: repeat(3, minmax(0, 1fr)); }
body.template-pairs section > *,
body.template-quiet section > * { grid-column: 1 / -1; }
body.template-pairs section figure,
body.template-quiet section figure { grid-column: auto; }
@media (max-width: 640px) {
  body.template-pairs section,
  body.template-quiet section { grid-template-columns: minmax(0, 1fr); }
}
footer { margin-top: 40px; padding-top: 16px; border-top: 1px solid var(--line); }
footer a { color: inherit; }
footer.closing { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; justify-content: space-between; }
footer.closing .meta { color: var(--muted); margin: 0; font-size: 0.9rem; }
footer.closing a.pdf { display: inline-block; padding: 10px 16px; border: 1px solid var(--line); border-radius: 999px; text-decoration: none; background: var(--card); }
form.unlock { max-width: 360px; margin: 15vh auto 0; background: var(--card); border: 1px solid var(--line); border-radius: 12px; padding: 24px; }
form.unlock h1 { font-size: 1.2rem; margin: 0 0 16px; }
form.unlock label { display: block; margin: 0 0 6px; font-size: 0.92rem; }
form.unlock input { width: 100%; padding: 10px 12px; font-size: 1rem; border: 1px solid var(--line); border-radius: 8px; background: var(--bg); color: var(--fg); }
form.unlock input[aria-invalid="true"] { border-color: var(--danger); }
form.unlock button { margin-top: 12px; width: 100%; padding: 10px 12px; font-size: 1rem; border: 0; border-radius: 8px; background: var(--fg); color: var(--bg); cursor: pointer; }
form.unlock .error { color: var(--danger); margin: 12px 0 0; font-size: 0.92rem; }
.notfound { max-width: 520px; margin: 18vh auto 0; text-align: center; }
`

const publicPageHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>{{.Title}} – Ideen</title>
<style>` + sharedCSS + `</style>
</head>
<body class="template-{{.Template}}">
<main>
<header>
<h1>{{.Title}}</h1>
<p class="meta">Geteiltes Moodboard</p>
</header>
{{if .Intro}}<p class="intro">{{.Intro}}</p>{{end}}
{{range .Sections}}
<section>
<h2>{{.Title}}</h2>
{{range .Blocks}}
{{if eq .Kind "text"}}
<p class="text">{{.Text}}</p>
{{else if .ImageURL}}
<figure>
<img src="{{.ImageURL}}" alt="{{.Alt}}" loading="lazy">
{{if .Text}}<figcaption>{{.Text}}</figcaption>{{end}}
</figure>
{{end}}
{{end}}
</section>
{{end}}
{{if .Outro}}<p class="outro">{{.Outro}}</p>{{end}}
<footer class="closing">
<p class="meta">Zum Mitnehmen</p>
<a class="pdf" href="{{.PDFURL}}">Moodboard als PDF</a>
</footer>
</main>
</body>
</html>
`

const unlockPageHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Moodboard ansehen – Ideen</title>
<style>` + sharedCSS + `</style>
</head>
<body>
<main>
<form class="unlock" method="post" action="/p/{{.Token}}/unlock">
<h1>Dieses Moodboard ist geschützt</h1>
<label for="unlock-password">Passwort</label>
<input id="unlock-password" type="password" name="password" autocomplete="current-password" required autofocus{{if .Error}} aria-invalid="true" aria-describedby="unlock-error"{{end}}>
<button type="submit">Ansehen</button>
{{if .Error}}<p class="error" id="unlock-error" role="alert">{{.Error}}</p>{{end}}
</form>
</main>
</body>
</html>
`

const notFoundHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Nicht gefunden – Ideen</title>
<style>` + sharedCSS + `</style>
</head>
<body>
<main class="notfound">
<h1>Nicht gefunden</h1>
<p>Dieser Link ist ungültig, wurde zurückgezogen oder ist abgelaufen.</p>
</main>
</body>
</html>
`
