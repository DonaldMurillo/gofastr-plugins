package tour

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"sync"
)

// Embedded built runtime + stylesheet. tour.js is produced by `npm run build`
// under js/ (esbuild IIFE that attaches window.gofastrTour); tour.css is the
// token-only overlay stylesheet copied verbatim from js/src/tour.css. Both
// are NON-framed host-page assets (trusted plugin — no sandboxed iframe), so
// they are served plain with correct Content-Types and no CORP relaxation.
//
// Rebuild after editing js/src: `cd tour/js && npm run build`.
//
//go:embed assets/tour.js
var tourJSBytes []byte

//go:embed assets/tour.css
var tourCSSBytes []byte

// Silence the unused-import lint when embed's only role is the directives
// above: the directives ARE the use, but gofmt-go's vet is happy as-is.
var _ = embed.FS{}

type tourAssets struct {
	jsURL  string
	cssURL string
	js     []byte // tour.js rewritten to load cssURL
}

var (
	assetsOnce sync.Once
	assetsInfo tourAssets
)

func hashedAssets() tourAssets {
	assetsOnce.Do(func() {
		shortHash := func(b []byte) string {
			sum := sha256.Sum256(b)
			return hex.EncodeToString(sum[:8])
		}
		cssURL := RoutePrefix + "/tour." + shortHash(tourCSSBytes) + ".css"
		oldRef := []byte(`"` + TourCSSURL + `"`)
		if bytes.Count(tourJSBytes, oldRef) != 1 {
			panic("tour: tour.js does not have one " + string(oldRef))
		}
		js := bytes.Replace(tourJSBytes, oldRef, []byte(`"`+cssURL+`"`), 1)
		assetsInfo = tourAssets{
			jsURL:  RoutePrefix + "/tour." + shortHash(js) + ".js",
			cssURL: cssURL,
			js:     js,
		}
	})
	return assetsInfo
}
