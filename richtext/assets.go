package richtext

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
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

// editorFrame is the editor as one document. A browser downloads a script
// file again for every sandboxed frame, but keeps the document itself, so the
// script is inside it and its address changes with its content.
type editorFrame struct {
	url          string
	html, script []byte
	broker       []byte // host/broker.js, opening url
}

func composeFrame() editorFrame {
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
	f := editorFrame{script: read("editor.js")}
	f.html = swap(read("editor.html"), `<script src="./editor.js"></script>`, "<script>"+string(f.script)+"</script>")
	sum := sha256.Sum256(f.html)
	f.url = RoutePrefix + "/editor." + hex.EncodeToString(sum[:8]) + ".html"
	f.broker = swap(brokerJSBytes, `"`+EditorHTMLURL+`"`, `"`+f.url+`"`)
	return f
}
