package imageedit

import (
	"bytes"
	"image"
	"image/png"
	"slices"
	"sync"
)

const (
	sampleWidth, sampleHeight  = 960, 640
	cardX, cardY, cardW, cardH = 72, 372, 560, 200
	titleScale, tokenScale     = 4, 5
	noticeScale                = 2
	titleDY, tokenDY, noticeDY = 28, 88, 158
	tokenText                  = "SK-LIVE-9F2K-77QZ"
)

var (
	tokenX     = cardX + 28
	tokenY     = cardY + tokenDY
	tokenW     = len(tokenText) * 6 * tokenScale
	sampleOnce sync.Once
	samplePNG  []byte
)

// SampleTokenRect returns the source-image rect covering the sample's visible secret token.
func SampleTokenRect() Rect { return Rect{X: tokenX, Y: tokenY, W: tokenW, H: 7 * tokenScale} }

// SampleImage returns a copy of the cached generated demo PNG bytes.
func SampleImage() []byte {
	sampleOnce.Do(func() {
		var buf bytes.Buffer
		if err := png.Encode(&buf, generateSample()); err != nil {
			panic("imageedit: encode sample: " + err.Error())
		}
		samplePNG = buf.Bytes()
	})
	return slices.Clone(samplePNG)
}

func lerpColor(a, b rgba, tNum, tDen int) rgba {
	mix := func(av, bv uint8) uint8 {
		s := int(av)*(tDen-tNum) + int(bv)*tNum
		return uint8(min((s*2+tDen)/(2*tDen), 255))
	}
	return rgba{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), 255}
}

func generateSample() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, sampleWidth, sampleHeight))
	top, horizon := rgba{0xBF, 0xD7, 0xEE, 255}, rgba{0xF3, 0xE7, 0xD3, 255}
	for y := range sampleHeight {
		fillRect(img, 0, y, sampleWidth, 1, lerpColor(top, horizon, y, sampleHeight-1))
	}
	sunCX, sunCY, sunR := 764, 132, 58
	sun, sunRing := rgba{0xF2, 0xC1, 0x4E, 255}, rgba{0xD9, 0xA4, 0x37, 255}
	for y := sunCY - sunR - 6; y <= sunCY+sunR+6 && y < sampleHeight; y++ {
		for x := sunCX - sunR - 6; x <= sunCX+sunR+6 && x < sampleWidth; x++ {
			d2 := (x-sunCX)*(x-sunCX) + (y-sunCY)*(y-sunCY)
			if d2 <= sunR*sunR {
				setPixel(img, x, y, sun)
			} else if d2 <= (sunR+6)*(sunR+6) {
				setPixel(img, x, y, sunRing)
			}
		}
	}
	drawTriangle(img, 340, 148, 372, 190, rgba{0x8A, 0x9B, 0xB0, 255})
	drawTriangle(img, 660, 212, 372, 160, rgba{0x54, 0x6A, 0x7F, 255})
	fillRect(img, 0, 372, sampleWidth, sampleHeight-372, rgba{0x6C, 0x8F, 0x5A, 255})
	fillRect(img, 0, 372, sampleWidth, 8, rgba{0x53, 0x71, 0x45, 255})

	fillRect(img, cardX+8, cardY+8, cardW, cardH, rgba{0x33, 0x38, 0x3E, 255})
	fillRect(img, cardX, cardY, cardW, cardH, rgba{0xFA, 0xFB, 0xFC, 255})
	ink := rgba{0x1F, 0x29, 0x33, 255}
	strokeRect(img, Rect{cardX, cardY, cardW, cardH}, 3, ink)
	drawText(img, cardX+28, cardY+titleDY, "FIELD REPORT 042", titleScale, ink)
	drawText(img, tokenX, tokenY, tokenText, tokenScale, rgba{0xC0, 0x2E, 0x22, 255})
	drawText(img, cardX+28, cardY+noticeDY, "REDACT THE TOKEN BEFORE SHARING", noticeScale, rgba{0x64, 0x74, 0x82, 255})
	strokeRect(img, Rect{900, 20, 36, 36}, 3, ink)
	strokeRect(img, Rect{20, 20, 36, 36}, 3, ink)
	return img
}

func setPixel(img *image.NRGBA, x, y int, c rgba) {
	if x < 0 || y < 0 || x >= img.Rect.Dx() || y >= img.Rect.Dy() {
		return
	}
	i := (y*img.Rect.Dx() + x) * 4
	img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, 255
}

func drawTriangle(img *image.NRGBA, ax, ay, by, halfWidth int, c rgba) {
	if by <= ay || halfWidth <= 0 {
		return
	}
	for y := ay; y <= by; y++ {
		if y >= 0 && y < img.Rect.Dy() {
			num, den := y-ay, by-ay
			half := (halfWidth*num + den - 1) / den
			fillRect(img, ax-half, y, 2*half+1, 1, c)
		}
	}
}
