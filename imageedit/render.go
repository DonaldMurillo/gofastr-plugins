package imageedit

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"unicode/utf8"
)

var (
	ErrTooLarge          = errors.New("image exceeds a size or dimension cap")
	ErrUnsupportedFormat = errors.New("unsupported image format (want png or jpeg)")
	ErrBadDoc            = errors.New("invalid imageedit-v1 doc")
	ErrCropOutside       = errors.New("crop rect outside the image")
	ErrSrcMismatch       = errors.New("source image digest mismatch")
	ErrRedactionLeak     = errors.New("redaction verification failed")
	ErrConflict          = errors.New("conflicting revision")
)

const (
	maxAnnotations = 64
	maxRedactions  = 64
	maxTextLen     = 64
	maxStrokeWidth = 64
	maxGlyphScale  = 32
	maxIDLen       = 64
	maxSHA256Len   = 64
	maxRefLen      = 128
)

type rgba struct{ R, G, B, A uint8 }

func parseHexColor(s string) (rgba, error) {
	if len(s) != 7 || s[0] != '#' {
		return rgba{}, fmt.Errorf("color %q must be #RRGGBB", s)
	}
	var v [3]uint8
	for i := range 3 {
		hi, err := hexVal(s[1+i*2])
		if err != nil {
			return rgba{}, err
		}
		lo, err := hexVal(s[2+i*2])
		if err != nil {
			return rgba{}, err
		}
		v[i] = hi<<4 | lo
	}
	return rgba{v[0], v[1], v[2], 255}, nil
}

func hexVal(c byte) (uint8, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	}
	return 0, fmt.Errorf("bad hex digit %q", string(rune(c)))
}

// ValidateDoc checks an operation list against structural bounds.
func ValidateDoc(doc Doc) error {
	switch {
	case doc.Rotate != 0 && doc.Rotate != 90 && doc.Rotate != 180 && doc.Rotate != 270:
		return fmt.Errorf("%w: rotate must be 0, 90, 180 or 270 (got %d)", ErrBadDoc, doc.Rotate)
	case doc.Src.Kind != "" && doc.Src.Kind != "id":
		return fmt.Errorf("%w: src.kind must be \"id\"", ErrBadDoc)
	case len(doc.Src.Ref) > maxRefLen:
		return fmt.Errorf("%w: src.ref too long", ErrBadDoc)
	case len(doc.Src.SHA256) > maxSHA256Len:
		return fmt.Errorf("%w: src.sha256 too long", ErrBadDoc)
	case doc.Crop != nil && (doc.Crop.W <= 0 || doc.Crop.H <= 0):
		return fmt.Errorf("%w: crop must have positive w and h", ErrBadDoc)
	case len(doc.Annotations) > maxAnnotations:
		return fmt.Errorf("%w: too many annotations (max %d)", ErrBadDoc, maxAnnotations)
	case len(doc.Redactions) > maxRedactions:
		return fmt.Errorf("%w: too many redactions (max %d)", ErrBadDoc, maxRedactions)
	}
	for _, a := range doc.Annotations {
		if err := validateAnnotation(a); err != nil {
			return err
		}
	}
	for _, r := range doc.Redactions {
		if len(r.ID) > maxIDLen {
			return fmt.Errorf("%w: redaction id too long", ErrBadDoc)
		}
		if r.Rect.W <= 0 || r.Rect.H <= 0 {
			return fmt.Errorf("%w: redaction %q needs positive w/h", ErrBadDoc, r.ID)
		}
		if _, err := parseHexColor(r.Fill); err != nil {
			return fmt.Errorf("%w: redaction %q: %v", ErrBadDoc, r.ID, err)
		}
	}
	return nil
}

func validateAnnotation(a Annotation) error {
	if len(a.ID) > maxIDLen {
		return fmt.Errorf("%w: annotation id too long", ErrBadDoc)
	}
	if _, err := parseHexColor(a.Color); err != nil {
		return fmt.Errorf("%w: annotation %q: %v", ErrBadDoc, a.ID, err)
	}
	if a.Width < 1 || a.Width > maxStrokeWidth {
		return fmt.Errorf("%w: annotation %q: width must be 1..%d", ErrBadDoc, a.ID, maxStrokeWidth)
	}
	switch a.Type {
	case "rect":
		if a.W <= 0 || a.H <= 0 {
			return fmt.Errorf("%w: rect annotation %q needs positive w/h", ErrBadDoc, a.ID)
		}
	case "arrow":
	case "text":
		if a.Size < 1 || a.Size > maxGlyphScale {
			return fmt.Errorf("%w: text annotation %q: size must be 1..%d", ErrBadDoc, a.ID, maxGlyphScale)
		}
		if len(a.Text) > maxTextLen {
			return fmt.Errorf("%w: text annotation %q too long (max %d)", ErrBadDoc, a.ID, maxTextLen)
		}
	default:
		return fmt.Errorf("%w: unknown annotation type %q", ErrBadDoc, a.Type)
	}
	return nil
}

func decodeCapped(src []byte, maxDim, maxPixels int) (image.Image, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(src))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, "", ErrUnsupportedFormat
	}
	if cfg.Width > maxDim || cfg.Height > maxDim || cfg.Width*cfg.Height > maxPixels {
		return nil, "", fmt.Errorf("%w: %d×%d exceeds the dimension or pixel cap", ErrTooLarge, cfg.Width, cfg.Height)
	}
	img, format2, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, "", ErrUnsupportedFormat
	}
	if format2 != "" {
		format = format2
	}
	return img, format, nil
}

func toNRGBA(src image.Image) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

func effectiveCrop(img *image.NRGBA, crop *Rect) Rect {
	full := Rect{W: img.Rect.Dx(), H: img.Rect.Dy()}
	if crop == nil {
		return full
	}
	x0, y0 := clampInt(crop.X, 0, full.W), clampInt(crop.Y, 0, full.H)
	x1, y1 := clampInt(crop.X+crop.W, 0, full.W), clampInt(crop.Y+crop.H, 0, full.H)
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func clampInt(v, lo, hi int) int { return max(lo, min(hi, v)) }

func mapPoint(px, py int, crop Rect, rot int) (int, int) {
	x, y := px-crop.X, py-crop.Y
	switch rot {
	case 90:
		return crop.H - 1 - y, x
	case 180:
		return crop.W - 1 - x, crop.H - 1 - y
	case 270:
		return y, crop.W - 1 - x
	default:
		return x, y
	}
}

func mapRect(r, crop Rect, rot int) Rect {
	x1, y1 := mapPoint(r.X, r.Y, crop, rot)
	x2, y2 := mapPoint(r.X+r.W-1, r.Y, crop, rot)
	x3, y3 := mapPoint(r.X, r.Y+r.H-1, crop, rot)
	x4, y4 := mapPoint(r.X+r.W-1, r.Y+r.H-1, crop, rot)
	minX, maxX := min(x1, x2, x3, x4), max(x1, x2, x3, x4)
	minY, maxY := min(y1, y2, y3, y4), max(y1, y2, y3, y4)
	return Rect{X: minX, Y: minY, W: maxX - minX + 1, H: maxY - minY + 1}
}

func outDims(crop Rect, rot int) (int, int) {
	if rot == 90 || rot == 270 {
		return crop.H, crop.W
	}
	return crop.W, crop.H
}

func fillRect(img *image.NRGBA, x, y, w, h int, c rgba) {
	if w <= 0 || h <= 0 {
		return
	}
	iw, ih := img.Rect.Dx(), img.Rect.Dy()
	x0, y0 := clampInt(x, 0, iw), clampInt(y, 0, ih)
	x1, y1 := clampInt(x+w, 0, iw), clampInt(y+h, 0, ih)
	for yy := y0; yy < y1; yy++ {
		row := img.Pix[(yy*iw+x0)*4 : (yy*iw+x1)*4]
		for i := 0; i < len(row); i += 4 {
			row[i], row[i+1], row[i+2], row[i+3] = c.R, c.G, c.B, c.A
		}
	}
}

func strokeRect(img *image.NRGBA, r Rect, t int, c rgba) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	tTop := min(t, r.H)
	fillRect(img, r.X, r.Y, r.W, tTop, c)
	rem := r.H - tTop
	if rem <= 0 {
		return
	}
	tBot := min(t, rem)
	fillRect(img, r.X, r.Y+r.H-tBot, r.W, tBot, c)
	remH := r.H - tTop - tBot
	if remH <= 0 {
		return
	}
	tL := min(t, r.W)
	fillRect(img, r.X, r.Y+tTop, tL, remH, c)
	if remW := r.W - tL; remW > 0 {
		tR := min(t, remW)
		fillRect(img, r.X+r.W-tR, r.Y+tTop, tR, remH, c)
	}
}

func drawLine(img *image.NRGBA, x1, y1, x2, y2, t int, c rgba) {
	dx, dy := absInt(x2-x1), -absInt(y2-y1)
	sx, sy := 1, 1
	if x1 > x2 {
		sx = -1
	}
	if y1 > y2 {
		sy = -1
	}
	off := (t - 1) / 2
	for err, x, y := dx+dy, x1, y1; ; {
		fillRect(img, x-off, y-off, t, t, c)
		if x == x2 && y == y2 {
			return
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x += sx
		}
		if e2 <= dx {
			err += dx
			y += sy
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func isqrt(n int) int {
	if n <= 0 {
		return 0
	}
	lo, hi := 0, n
	for lo < hi {
		if mid := (lo + hi + 1) / 2; mid*mid <= n {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

func drawArrow(img *image.NRGBA, x1, y1, x2, y2, t int, c rgba) {
	drawLine(img, x1, y1, x2, y2, t, c)
	dx, dy := x2-x1, y2-y1
	length := isqrt(dx*dx + dy*dy)
	if length == 0 {
		return
	}
	L := min(3*t+5, length)
	bx, by := dx*L/length, dy*L/length
	drawLine(img, x2, y2, x2-bx+by/2, y2-by-bx/2, t, c)
	drawLine(img, x2, y2, x2-bx-by/2, y2-by+bx/2, t, c)
}

func drawText(img *image.NRGBA, x, y int, s string, scale int, c rgba) {
	cursor := 0
	for _, ch := range s {
		if ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		if rows, ok := bitmapFont[ch]; ok {
			for row, bits := range rows {
				for col := range 5 {
					if bits&(1<<(4-col)) != 0 {
						fillRect(img, x+(cursor+col)*scale, y+row*scale, scale, scale, c)
					}
				}
			}
		}
		cursor += 6
	}
}

// TextWidth is the advance width of s at scale in pixels.
func TextWidth(s string, scale int) int { return utf8.RuneCountInString(s) * 6 * scale }

// bitmapFont is the 5×7 glyph table matching js/src/font.ts (7 rows × 5-bit masks, MSB = left).
var bitmapFont = map[rune][7]byte{
	'A': {14, 17, 17, 31, 17, 17, 17}, 'B': {30, 17, 17, 30, 17, 17, 30},
	'C': {14, 17, 16, 16, 16, 17, 14}, 'D': {30, 17, 17, 17, 17, 17, 30},
	'E': {31, 16, 16, 30, 16, 16, 31}, 'F': {31, 16, 16, 30, 16, 16, 16},
	'G': {14, 17, 16, 23, 17, 17, 14}, 'H': {17, 17, 17, 31, 17, 17, 17},
	'I': {31, 4, 4, 4, 4, 4, 31}, 'J': {7, 2, 2, 2, 2, 18, 12},
	'K': {17, 18, 20, 24, 20, 18, 17}, 'L': {16, 16, 16, 16, 16, 16, 31},
	'M': {17, 27, 21, 21, 17, 17, 17}, 'N': {17, 25, 21, 19, 17, 17, 17},
	'O': {14, 17, 17, 17, 17, 17, 14}, 'P': {30, 17, 17, 30, 16, 16, 16},
	'Q': {14, 17, 17, 17, 21, 18, 13}, 'R': {30, 17, 17, 30, 20, 18, 17},
	'S': {14, 17, 16, 14, 1, 17, 14}, 'T': {31, 4, 4, 4, 4, 4, 4},
	'U': {17, 17, 17, 17, 17, 17, 14}, 'V': {17, 17, 17, 17, 17, 10, 4},
	'W': {17, 17, 17, 21, 21, 27, 17}, 'X': {17, 17, 10, 4, 10, 17, 17},
	'Y': {17, 17, 10, 4, 4, 4, 4}, 'Z': {31, 1, 2, 4, 8, 16, 31},
	'0': {14, 19, 21, 21, 21, 25, 14}, '1': {4, 12, 4, 4, 4, 4, 31},
	'2': {14, 17, 1, 2, 4, 8, 31}, '3': {30, 1, 1, 14, 1, 1, 30},
	'4': {2, 6, 10, 18, 31, 2, 2}, '5': {31, 16, 30, 1, 1, 17, 14},
	'6': {6, 8, 16, 30, 17, 17, 14}, '7': {31, 1, 2, 4, 8, 8, 8},
	'8': {14, 17, 17, 14, 17, 17, 14}, '9': {14, 17, 17, 15, 1, 2, 12},
	'-': {0, 0, 0, 31, 0, 0, 0}, '_': {0, 0, 0, 0, 0, 0, 31},
	'.': {0, 0, 0, 0, 0, 4, 0}, ':': {0, 4, 0, 0, 0, 4, 0},
	'/': {1, 1, 2, 4, 8, 16, 16}, '+': {0, 4, 4, 31, 4, 4, 0},
	'#': {10, 10, 31, 10, 31, 10, 10}, ' ': {},
}

// ComposeResult carries the final and pre-redaction composites plus output-space redaction rects.
type ComposeResult struct {
	Out, Pre       *image.NRGBA
	RedactionRects []Rect
	Width, Height  int
}

func compose(src *image.NRGBA, doc Doc) (*ComposeResult, error) {
	crop := effectiveCrop(src, doc.Crop)
	if crop.W <= 0 || crop.H <= 0 {
		return nil, ErrCropOutside
	}
	ow, oh := outDims(crop, doc.Rotate)
	pre := image.NewNRGBA(image.Rect(0, 0, ow, oh))
	sw := src.Rect.Dx()
	for py := crop.Y; py < crop.Y+crop.H; py++ {
		for px := crop.X; px < crop.X+crop.W; px++ {
			ox, oy := mapPoint(px, py, crop, doc.Rotate)
			si, oi := (py*sw+px)*4, (oy*ow+ox)*4
			copy(pre.Pix[oi:oi+4], src.Pix[si:si+4])
		}
	}
	for _, a := range doc.Annotations {
		c, err := parseHexColor(a.Color)
		if err != nil {
			return nil, fmt.Errorf("%w: annotation %q: %v", ErrBadDoc, a.ID, err)
		}
		switch a.Type {
		case "rect":
			strokeRect(pre, mapRect(Rect{a.X, a.Y, a.W, a.H}, crop, doc.Rotate), a.Width, c)
		case "arrow":
			x1, y1 := mapPoint(a.X, a.Y, crop, doc.Rotate)
			x2, y2 := mapPoint(a.X2, a.Y2, crop, doc.Rotate)
			drawArrow(pre, x1, y1, x2, y2, a.Width, c)
		case "text":
			tx, ty := mapPoint(a.X, a.Y, crop, doc.Rotate)
			drawText(pre, tx, ty, a.Text, a.Size, c)
		}
	}
	out := image.NewNRGBA(image.Rect(0, 0, ow, oh))
	copy(out.Pix, pre.Pix)
	rects := make([]Rect, 0, len(doc.Redactions))
	for _, r := range doc.Redactions {
		c, err := parseHexColor(r.Fill)
		if err != nil {
			return nil, fmt.Errorf("%w: redaction %q: %v", ErrBadDoc, r.ID, err)
		}
		m := mapRect(r.Rect, crop, doc.Rotate)
		fillRect(out, m.X, m.Y, m.W, m.H, c)
		rects = append(rects, m)
	}
	return &ComposeResult{Out: out, Pre: pre, RedactionRects: rects, Width: ow, Height: oh}, nil
}

// VerifyReport is the bounded audit record accompanying every export.
type VerifyReport struct {
	RedactionsChecked int      `json:"redactionsChecked"`
	Failed            []string `json:"failed,omitempty"`
	Vacuous           []string `json:"vacuous,omitempty"`
	EXIFStripped      bool     `json:"exifStripped"`
	DimensionsMatch   bool     `json:"dimensionsMatch"`
	PixelsSampled     int      `json:"pixelsSampled"`
	Pass              bool     `json:"pass"`
}

func verifyRedactions(out, pre *image.NRGBA, rects []Rect, doc Doc) VerifyReport {
	rep := VerifyReport{RedactionsChecked: len(rects), Pass: true}
	ow, oh := out.Rect.Dx(), out.Rect.Dy()
	for i, r := range rects {
		id := doc.Redactions[i].ID
		fill, err := parseHexColor(doc.Redactions[i].Fill)
		if err != nil {
			rep.Failed = append(rep.Failed, id)
			rep.Pass = false
			continue
		}
		x0, y0 := clampInt(r.X, 0, ow), clampInt(r.Y, 0, oh)
		x1, y1 := clampInt(r.X+r.W, 0, ow), clampInt(r.Y+r.H, 0, oh)
		leak, vacuous := false, true
		for y := y0; y < y1 && !leak; y++ {
			for x := x0; x < x1; x++ {
				oi := (y*ow + x) * 4
				rep.PixelsSampled++
				if out.Pix[oi] != fill.R || out.Pix[oi+1] != fill.G || out.Pix[oi+2] != fill.B {
					leak = true
					break
				}
				if pre.Pix[oi] != fill.R || pre.Pix[oi+1] != fill.G || pre.Pix[oi+2] != fill.B {
					vacuous = false
				}
			}
		}
		if leak {
			rep.Failed = append(rep.Failed, id)
			rep.Pass = false
		}
		if vacuous {
			rep.Vacuous = append(rep.Vacuous, id)
		}
	}
	return rep
}

func scanEXIF(format string, b []byte) bool {
	return !bytes.Contains(b, []byte("Exif\x00\x00")) &&
		(format != "png" || !bytes.Contains(b, []byte("eXIf")))
}

// RenderOutput is the finished export artifact plus its verification.
type RenderOutput struct {
	Bytes  []byte
	Format string
	Width  int
	Height int
	SHA256 string
	Report VerifyReport
}

func renderDoc(src []byte, doc Doc, srcDigest string, jpegQuality int) (*RenderOutput, error) {
	if err := ValidateDoc(doc); err != nil {
		return nil, err
	}
	if srcDigest != "" && digestHex(src) != srcDigest {
		return nil, ErrSrcMismatch
	}
	img, format, err := decodeCapped(src, defaultMaxDim, defaultMaxPixels)
	if err != nil {
		return nil, err
	}
	if format == "jpg" {
		format = "jpeg"
	}
	if format != "png" && format != "jpeg" {
		return nil, ErrUnsupportedFormat
	}
	res, err := compose(toNRGBA(img), doc)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if format == "jpeg" {
		err = jpeg.Encode(&buf, res.Out, &jpeg.Options{Quality: jpegQuality})
	} else {
		err = png.Encode(&buf, res.Out)
	}
	if err != nil {
		return nil, err
	}
	outBytes := buf.Bytes()
	rep := verifyRedactions(res.Out, res.Pre, res.RedactionRects, doc)
	rep.EXIFStripped = scanEXIF(format, outBytes)
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(outBytes))
	rep.DimensionsMatch = cfgErr == nil && cfg.Width == res.Width && cfg.Height == res.Height
	if !rep.EXIFStripped || !rep.DimensionsMatch {
		rep.Pass = false
	}
	if !rep.Pass {
		return nil, ErrRedactionLeak
	}
	return &RenderOutput{
		Bytes: outBytes, Format: format, Width: res.Width, Height: res.Height,
		SHA256: digestHex(outBytes), Report: rep,
	}, nil
}
