package richtext

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"sync"
)

// Embedded client assets. editor.html / editor.js / editor.css are produced by
// the editor build (Worker A/D) and live under assets/; host/broker.js is this
// plugin's adapter over the generic platform broker. All are served same-origin
// so the host's strict CSP is satisfied by default-src 'self' with zero core
// CSP edits.
//
// The framed editor assets and the host-page broker adapter are now served by
// the platform [pluginhost.AssetServer], which owns the framing/CORP/CSP header
// relaxation (the client-side isolation contract). This file only owns the
// embeds.
//
//go:embed assets
var assetsFS embed.FS

//go:embed host/broker.js
var brokerJSBytes []byte

// framedAssets returns the embedded editor asset filesystem (the assets/*
// subtree) for the platform AssetServer. The path is compile-time fixed by
// go:embed, so fs.Sub only fails on a build mistake — panic surfaces it loudly.
func framedAssets() fs.FS {
	sub, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		panic("richtext: embed assets sub: " + err.Error())
	}
	return sub
}

// licensesFile holds the notices of the libraries inside the editor bundles.
const licensesFile = "licenses.txt"

// editorFrame is the editor as one document plus pre-loaded legacy and trusted
// assets. A browser downloads a script file again for every sandboxed frame,
// but keeps the document itself, so the script is inside it and its address
// changes with its content.
type editorFrame struct {
	url          string
	html, script []byte
	broker       []byte // host/broker.js, opening url

	// Pre-loaded bytes for legacy unhashed routes (served via AddBytes, zero fs.ReadFile per request).
	rawHTML, rawCSS, licenses []byte

	// Trusted in-page mount assets with content-hashed immutable URLs.
	inlineJS, scopedCSS       []byte
	inlineJSURL, scopedCSSURL string
}

var (
	composedOnce  sync.Once
	composedFrame editorFrame
)

func composeFrame() editorFrame {
	composedOnce.Do(func() {
		read := func(name string) []byte {
			b, err := fs.ReadFile(framedAssets(), name)
			if err != nil {
				panic("richtext: " + err.Error())
			}
			return b
		}
		swap := func(in []byte, old, new string) []byte {
			if bytes.Count(in, []byte(old)) != 1 {
				panic("richtext: the editor assets do not have one " + old)
			}
			return bytes.Replace(in, []byte(old), []byte(new), 1)
		}
		shortHash := func(b []byte) string {
			sum := sha256.Sum256(b)
			return hex.EncodeToString(sum[:8])
		}
		f := editorFrame{
			rawHTML:   read("editor.html"),
			script:    read("editor.js"),
			rawCSS:    read("editor.css"),
			licenses:  read(licensesFile),
			inlineJS:  read("editor-inline.js"),
			scopedCSS: read("editor-scoped.css"),
		}
		f.html = swap(f.rawHTML, `<script src="./editor.js"></script>`, "<script>"+string(f.script)+"</script>")
		f.url = RoutePrefix + "/editor." + shortHash(f.html) + ".html"
		f.broker = swap(brokerJSBytes, `"`+EditorHTMLURL+`"`, `"`+f.url+`"`)
		f.inlineJSURL = RoutePrefix + "/editor-inline." + shortHash(f.inlineJS) + ".js"
		f.scopedCSSURL = RoutePrefix + "/editor-scoped." + shortHash(f.scopedCSS) + ".css"
		composedFrame = f
	})
	return composedFrame
}
