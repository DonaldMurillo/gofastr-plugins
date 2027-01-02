package mermaid

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"sync"
)

//go:embed assets
var assetsFS embed.FS

//go:embed host/adapter.js
var adapterJSBytes []byte

func framedAssets() fs.FS {
	sub, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		panic("mermaid: embed assets sub: " + err.Error())
	}
	return sub
}

type diagramFrame struct {
	url            string
	html, script   []byte
	rawHTML, rawJS []byte
	rawCSS         []byte
	adapter        []byte
}

var (
	composedOnce  sync.Once
	composedFrame diagramFrame
)

func composeFrame() diagramFrame {
	composedOnce.Do(func() {
		read := func(name string) []byte {
			b, err := fs.ReadFile(framedAssets(), name)
			if err != nil {
				panic("mermaid: " + err.Error())
			}
			return b
		}
		swap := func(in []byte, old, new string) []byte {
			if bytes.Count(in, []byte(old)) != 1 {
				panic("mermaid: assets do not have one " + old)
			}
			return bytes.Replace(in, []byte(old), []byte(new), 1)
		}
		rawHTML := read("diagram.html")
		rawJS := read("diagram.js")
		rawCSS := read("diagram.css")
		inlineJS := bytes.ReplaceAll(rawJS, []byte("<!--"), []byte(`\x3c!--`))
		inlineJS = bytes.ReplaceAll(inlineJS, []byte("\r"), []byte(`\r`))
		html := swap(rawHTML, `<link rel="stylesheet" href="./diagram.css" />`, "<style>\n"+string(rawCSS)+"\n</style>")
		html = swap(html, `<script src="./diagram.js"></script>`, "<script>"+string(inlineJS)+"</script>")
		sum := sha256.Sum256(html)
		url := RoutePrefix + "/diagram." + hex.EncodeToString(sum[:8]) + ".html"
		composedFrame = diagramFrame{
			url:     url,
			html:    html,
			script:  inlineJS,
			rawHTML: rawHTML,
			rawJS:   rawJS,
			rawCSS:  rawCSS,
			adapter: swap(adapterJSBytes, `"`+DiagramHTMLURL+`"`, `"`+url+`"`),
		}
	})
	return composedFrame
}
