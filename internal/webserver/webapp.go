package webserver

import "embed"

// webAppFS embeds the browser client — the same Flutter app as the desktop
// build (frontend/), compiled for web (`flutter build web`) and copied into
// webapp/ at build time (release CI does this automatically; see
// internal/webserver/webapp/index.html's placeholder for the local-dev
// command). This replaced a hand-rolled vanilla-JS reimplementation that
// used to live here (Faz 1-4, yapacam.md) — it worked, but every feature it
// covered (providers, model management, accounts, auth) was a second,
// hand-maintained copy of logic frontend/ already had right, and it reliably
// fell behind or reimplemented things incorrectly (a live example: its
// providers panel let you "activate" an unconfigured, keyless provider with
// no warning — frontend/'s actual provider dialog never had that bug). One
// codebase, one set of bugs, compiled to every target (Linux/macOS/Windows/
// web) instead of maintaining a second implementation forever.
//
//go:embed all:webapp
var webAppFS embed.FS

// webAppMissingPage answers "/" when the binary was built without the web app:
// the placeholder index.html would load a script that is not there and leave an
// empty white page without a word. Both languages, because nobody has chosen one.
const webAppMissingPage = `<!DOCTYPE html>
<html lang="en">
<head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><title>Memo</title></head>
<body style="font-family: sans-serif; max-width: 34em; margin: 3em auto; padding: 0 1em; line-height: 1.5">
<h1>Memo</h1>
<p>Memo is running, but this build has no web app inside. Connect with the desktop or phone app, or use a release from <a href="https://memocpp.com">memocpp.com</a>.</p>
<p lang="tr">Memo çalışıyor, ama bu derlemenin içinde web uygulaması yok. Masaüstü ya da telefon uygulamasıyla bağlan veya <a href="https://memocpp.com">memocpp.com</a> adresindeki bir sürümü kullan.</p>
<p><small>From source: <code>cd frontend &amp;&amp; flutter build web --release &amp;&amp; cp -r build/web/* ../internal/webserver/webapp/</code></small></p>
</body>
</html>
`
