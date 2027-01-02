package chart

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
		panic("chart: embed assets sub: " + err.Error())
	}
	return sub
}

type chartFrame struct {
	url            string
	html, script   []byte
	rawHTML, rawJS []byte
	rawCSS         []byte
	adapter        []byte
}

var (
	composedOnce  sync.Once
	composedFrame chartFrame
)

func composeFrame() chartFrame {
	composedOnce.Do(func() {
		read := func(name string) []byte {
			b, err := fs.ReadFile(framedAssets(), name)
			if err != nil {
				panic("chart: " + err.Error())
			}
			return b
		}
		swap := func(in []byte, old, new string) []byte {
			if bytes.Count(in, []byte(old)) != 1 {
				panic("chart: assets do not have one " + old)
			}
			return bytes.Replace(in, []byte(old), []byte(new), 1)
		}
		rawHTML := read("chart.html")
		rawJS := read("chart.js")
		rawCSS := read("chart.css")
		inlineJS := bytes.ReplaceAll(rawJS, []byte("<!--"), []byte(`\x3c!--`))
		inlineJS = bytes.ReplaceAll(inlineJS, []byte("\r"), []byte(`\r`))
		html := swap(rawHTML, `<link rel="stylesheet" href="./chart.css" />`, "<style>\n"+string(rawCSS)+"\n</style>")
		html = swap(html, `<script src="./chart.js"></script>`, "<script>"+string(inlineJS)+"</script>")
		sum := sha256.Sum256(html)
		url := RoutePrefix + "/chart." + hex.EncodeToString(sum[:8]) + ".html"
		composedFrame = chartFrame{
			url:     url,
			html:    html,
			script:  inlineJS,
			rawHTML: rawHTML,
			rawJS:   rawJS,
			rawCSS:  rawCSS,
			adapter: swap(adapterJSBytes, `"`+ChartHTMLURL+`"`, `"`+url+`"`),
		}
	})
	return composedFrame
}
