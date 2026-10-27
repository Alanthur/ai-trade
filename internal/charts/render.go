package charts

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ai-trade/internal/exchange"
)

// A-share palette (up red / down green) — same polarity as console TRADE PnL.
var (
	colorUp   = color.RGBA{R: 220, G: 40, B: 40, A: 255}
	colorDown = color.RGBA{R: 30, G: 160, B: 70, A: 255}
	colorBG   = color.RGBA{R: 18, G: 20, B: 24, A: 255}
	colorGrid = color.RGBA{R: 45, G: 50, B: 58, A: 255}
	colorAxis = color.RGBA{R: 160, G: 168, B: 180, A: 255}
	colorText = color.RGBA{R: 220, G: 224, B: 230, A: 255}
	colorWick = color.RGBA{R: 200, G: 200, B: 210, A: 255}
)

// RenderOptions control PNG layout.
type RenderOptions struct {
	Width  int
	Height int
	Title  string
	// Loc labels x-axis in this timezone (default Local).
	Loc *time.Location
	// ColorStyle: "ashare" (default, up=red/down=green) or "western" (up=green/down=red).
	ColorStyle string
	// WindowStart / WindowEnd (half-open) fix the X-axis span to the wall-clock
	// chart window. Candles are placed by open_time so missing bars leave gaps
	// instead of pulling older lookback bars.
	WindowStart time.Time
	WindowEnd   time.Time
	// BarInterval e.g. 5m — used with the window to size slots (~24 for 2h).
	BarInterval time.Duration
}

// RenderCandles writes a candlestick PNG for bars (oldest → newest) to path.
// When WindowStart/End are set, the X-axis covers that full window and each
// candle is positioned by open_time (gaps OK; do not densify missing slots).
func RenderCandles(path string, bars []exchange.Kline, opts RenderOptions) error {
	if len(bars) == 0 {
		return fmt.Errorf("charts: no bars to render")
	}
	w, h := opts.Width, opts.Height
	if w <= 0 {
		w = 960
	}
	if h <= 0 {
		h = 540
	}
	loc := opts.Loc
	if loc == nil {
		loc = time.Local
	}

	upCol, downCol := colorUp, colorDown
	if strings.EqualFold(opts.ColorStyle, "western") {
		upCol, downCol = colorDown, colorUp
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fill(img, colorBG)

	const (
		padL = 72
		padR = 16
		padT = 36
		padB = 40
	)
	plotW := w - padL - padR
	plotH := h - padT - padB
	if plotW < 40 || plotH < 40 {
		return fmt.Errorf("charts: image too small")
	}

	lo, hi := priceRange(bars)
	if hi <= lo {
		hi = lo + 1
	}
	// 2% padding
	pad := (hi - lo) * 0.02
	lo -= pad
	hi += pad

	winStart, winEnd := opts.WindowStart, opts.WindowEnd
	useWindow := !winStart.IsZero() && winEnd.After(winStart)
	barIv := opts.BarInterval
	if barIv <= 0 {
		barIv = 5 * time.Minute
	}
	slots := len(bars)
	if useWindow {
		slots = int(winEnd.Sub(winStart) / barIv)
		if slots < 1 {
			slots = 1
		}
	}

	title := opts.Title
	if title == "" {
		title = string(bars[0].Symbol) + " " + string(bars[0].Interval)
	}
	drawString(img, 10, 12, title, colorText)
	if useWindow {
		drawString(img, 10, 24, fmt.Sprintf("bars=%d/%d  %s -> %s",
			len(bars), slots,
			winStart.In(loc).Format("01-02 15:04"),
			winEnd.In(loc).Format("01-02 15:04")), colorAxis)
	} else {
		drawString(img, 10, 24, fmt.Sprintf("bars=%d  %s -> %s",
			len(bars),
			bars[0].OpenTime.In(loc).Format("01-02 15:04"),
			bars[len(bars)-1].OpenTime.In(loc).Format("01-02 15:04")), colorAxis)
	}

	// Grid + price labels
	for i := 0; i <= 4; i++ {
		y := padT + plotH*i/4
		hline(img, padL, padL+plotW, y, colorGrid)
		px := hi - (hi-lo)*float64(i)/4
		drawString(img, 4, y-3, formatPrice(px), colorAxis)
	}
	// Frame
	rect(img, padL, padT, padL+plotW, padT+plotH, colorAxis)

	slot := float64(plotW) / float64(slots)
	bodyW := int(math.Max(2, math.Min(14, slot*0.6)))
	winDur := winEnd.Sub(winStart)

	for i, b := range bars {
		o := parseF(b.Open)
		c := parseF(b.Close)
		hgh := parseF(b.High)
		lw := parseF(b.Low)
		var cx int
		if useWindow {
			frac := b.OpenTime.Sub(winStart).Seconds() / winDur.Seconds()
			if frac < 0 {
				frac = 0
			}
			if frac > 1 {
				frac = 1
			}
			// Center candle in its 5m slot within the fixed window.
			cx = padL + int((frac+0.5/float64(slots))*float64(plotW))
		} else {
			cx = padL + int((float64(i)+0.5)*slot)
		}
		yO := priceY(o, lo, hi, padT, plotH)
		yC := priceY(c, lo, hi, padT, plotH)
		yH := priceY(hgh, lo, hi, padT, plotH)
		yL := priceY(lw, lo, hi, padT, plotH)

		col := upCol
		if c < o {
			col = downCol
		}
		// Wick
		vline(img, cx, yH, yL, colorWick)
		// Body
		top, bot := yO, yC
		if top > bot {
			top, bot = bot, top
		}
		if bot == top {
			bot = top + 1
		}
		fillRect(img, cx-bodyW/2, top, cx+bodyW/2, bot, col)
	}

	// X labels: window start / mid / end (or first/mid/last bar)
	if useWindow {
		for _, frac := range []float64{0, 0.5, 1} {
			x := padL + int(frac*float64(plotW))
			t := winStart.Add(time.Duration(frac * float64(winDur)))
			label := t.In(loc).Format("15:04")
			drawString(img, x-12, padT+plotH+8, label, colorAxis)
		}
	} else {
		n := len(bars)
		for _, idx := range []int{0, n / 2, n - 1} {
			if idx < 0 || idx >= n {
				continue
			}
			x := padL + int((float64(idx)+0.5)*slot)
			label := bars[idx].OpenTime.In(loc).Format("15:04")
			drawString(img, x-12, padT+plotH+8, label, colorAxis)
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir charts: %w", err)
	}
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create chart: %w", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return fmt.Errorf("encode png: %w", err)
	}
	return nil
}

// ChartFileName builds e.g. BTCUSDT-5m-20261027-1500-1700.png in local TZ.
func ChartFileName(symbol exchange.Symbol, interval exchange.KlineInterval, start, end time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	start = start.In(loc)
	end = end.In(loc)
	iv := string(interval)
	if iv == "" {
		iv = "5m"
	}
	return fmt.Sprintf("%s-%s-%s-%s.png",
		symbol, iv,
		start.Format("20060102-1504"),
		end.Format("1504"))
}

func priceRange(bars []exchange.Kline) (lo, hi float64) {
	lo = math.MaxFloat64
	hi = -math.MaxFloat64
	for _, b := range bars {
		for _, s := range []string{b.Low, b.High, b.Open, b.Close} {
			v := parseF(s)
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	return lo, hi
}

func priceY(px, lo, hi float64, padT, plotH int) int {
	frac := (hi - px) / (hi - lo)
	return padT + int(frac*float64(plotH))
}

func parseF(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}

func formatPrice(v float64) string {
	switch {
	case v >= 1000:
		return fmt.Sprintf("%.0f", v)
	case v >= 100:
		return fmt.Sprintf("%.1f", v)
	default:
		return fmt.Sprintf("%.2f", v)
	}
}

func fill(img *image.RGBA, c color.Color) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			img.Set(x, y, c)
		}
	}
}

func hline(img *image.RGBA, x0, x1, y int, c color.Color) {
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	for x := x0; x <= x1; x++ {
		set(img, x, y, c)
	}
}

func vline(img *image.RGBA, x, y0, y1 int, c color.Color) {
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	for y := y0; y <= y1; y++ {
		set(img, x, y, c)
	}
}

func rect(img *image.RGBA, x0, y0, x1, y1 int, c color.Color) {
	hline(img, x0, x1, y0, c)
	hline(img, x0, x1, y1, c)
	vline(img, x0, y0, y1, c)
	vline(img, x1, y0, y1, c)
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, c color.Color) {
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			set(img, x, y, c)
		}
	}
}

func set(img *image.RGBA, x, y int, c color.Color) {
	b := img.Bounds()
	if x < b.Min.X || x >= b.Max.X || y < b.Min.Y || y >= b.Max.Y {
		return
	}
	img.Set(x, y, c)
}

// Tiny 5x7 bitmap font for ASCII labels (no external font deps).
var glyph = map[rune][7]string{
	'0': {"01110", "10001", "10011", "10101", "11001", "10001", "01110"},
	'1': {"00100", "01100", "00100", "00100", "00100", "00100", "01110"},
	'2': {"01110", "10001", "00001", "00010", "00100", "01000", "11111"},
	'3': {"01110", "10001", "00001", "00110", "00001", "10001", "01110"},
	'4': {"00010", "00110", "01010", "10010", "11111", "00010", "00010"},
	'5': {"11111", "10000", "11110", "00001", "00001", "10001", "01110"},
	'6': {"00110", "01000", "10000", "11110", "10001", "10001", "01110"},
	'7': {"11111", "00001", "00010", "00100", "01000", "01000", "01000"},
	'8': {"01110", "10001", "10001", "01110", "10001", "10001", "01110"},
	'9': {"01110", "10001", "10001", "01111", "00001", "00010", "01100"},
	'A': {"01110", "10001", "10001", "11111", "10001", "10001", "10001"},
	'B': {"11110", "10001", "10001", "11110", "10001", "10001", "11110"},
	'C': {"01110", "10001", "10000", "10000", "10000", "10001", "01110"},
	'D': {"11110", "10001", "10001", "10001", "10001", "10001", "11110"},
	'E': {"11111", "10000", "10000", "11110", "10000", "10000", "11111"},
	'F': {"11111", "10000", "10000", "11110", "10000", "10000", "10000"},
	'G': {"01110", "10001", "10000", "10111", "10001", "10001", "01110"},
	'H': {"10001", "10001", "10001", "11111", "10001", "10001", "10001"},
	'I': {"01110", "00100", "00100", "00100", "00100", "00100", "01110"},
	'J': {"00111", "00010", "00010", "00010", "00010", "10010", "01100"},
	'K': {"10001", "10010", "10100", "11000", "10100", "10010", "10001"},
	'L': {"10000", "10000", "10000", "10000", "10000", "10000", "11111"},
	'M': {"10001", "11011", "10101", "10001", "10001", "10001", "10001"},
	'N': {"10001", "11001", "10101", "10011", "10001", "10001", "10001"},
	'O': {"01110", "10001", "10001", "10001", "10001", "10001", "01110"},
	'P': {"11110", "10001", "10001", "11110", "10000", "10000", "10000"},
	'Q': {"01110", "10001", "10001", "10001", "10101", "10010", "01101"},
	'R': {"11110", "10001", "10001", "11110", "10100", "10010", "10001"},
	'S': {"01111", "10000", "10000", "01110", "00001", "00001", "11110"},
	'T': {"11111", "00100", "00100", "00100", "00100", "00100", "00100"},
	'U': {"10001", "10001", "10001", "10001", "10001", "10001", "01110"},
	'V': {"10001", "10001", "10001", "10001", "10001", "01010", "00100"},
	'W': {"10001", "10001", "10001", "10001", "10101", "11011", "10001"},
	'X': {"10001", "10001", "01010", "00100", "01010", "10001", "10001"},
	'Y': {"10001", "10001", "01010", "00100", "00100", "00100", "00100"},
	'Z': {"11111", "00001", "00010", "00100", "01000", "10000", "11111"},
	'a': {"00000", "00000", "01110", "00001", "01111", "10001", "01111"},
	'b': {"10000", "10000", "11110", "10001", "10001", "10001", "11110"},
	'c': {"00000", "00000", "01110", "10000", "10000", "10001", "01110"},
	'd': {"00001", "00001", "01111", "10001", "10001", "10001", "01111"},
	'e': {"00000", "00000", "01110", "10001", "11111", "10000", "01110"},
	'f': {"00110", "01001", "01000", "11100", "01000", "01000", "01000"},
	'g': {"00000", "01111", "10001", "10001", "01111", "00001", "01110"},
	'h': {"10000", "10000", "11110", "10001", "10001", "10001", "10001"},
	'i': {"00100", "00000", "01100", "00100", "00100", "00100", "01110"},
	'j': {"00010", "00000", "00110", "00010", "00010", "10010", "01100"},
	'k': {"10000", "10000", "10010", "10100", "11000", "10100", "10010"},
	'l': {"01100", "00100", "00100", "00100", "00100", "00100", "01110"},
	'm': {"00000", "00000", "11010", "10101", "10101", "10001", "10001"},
	'n': {"00000", "00000", "11110", "10001", "10001", "10001", "10001"},
	'o': {"00000", "00000", "01110", "10001", "10001", "10001", "01110"},
	'p': {"00000", "00000", "11110", "10001", "10001", "11110", "10000"},
	'q': {"00000", "00000", "01111", "10001", "10001", "01111", "00001"},
	'r': {"00000", "00000", "10110", "11001", "10000", "10000", "10000"},
	's': {"00000", "00000", "01111", "10000", "01110", "00001", "11110"},
	't': {"01000", "01000", "11100", "01000", "01000", "01001", "00110"},
	'u': {"00000", "00000", "10001", "10001", "10001", "10011", "01101"},
	'v': {"00000", "00000", "10001", "10001", "10001", "01010", "00100"},
	'w': {"00000", "00000", "10001", "10001", "10101", "10101", "01010"},
	'x': {"00000", "00000", "10001", "01010", "00100", "01010", "10001"},
	'y': {"00000", "00000", "10001", "10001", "01111", "00001", "01110"},
	'z': {"00000", "00000", "11111", "00010", "00100", "01000", "11111"},
	' ': {"00000", "00000", "00000", "00000", "00000", "00000", "00000"},
	'-': {"00000", "00000", "00000", "11111", "00000", "00000", "00000"},
	'.': {"00000", "00000", "00000", "00000", "00000", "01100", "01100"},
	':': {"00000", "01100", "01100", "00000", "01100", "01100", "00000"},
	'/': {"00001", "00010", "00010", "00100", "01000", "01000", "10000"},
	'=': {"00000", "00000", "11111", "00000", "11111", "00000", "00000"},
	'+': {"00000", "00100", "00100", "11111", "00100", "00100", "00000"},
	'_': {"00000", "00000", "00000", "00000", "00000", "00000", "11111"},
}

func drawString(img *image.RGBA, x, y int, s string, c color.Color) {
	cx := x
	for _, r := range s {
		g, ok := glyph[r]
		if !ok {
			g = glyph[' ']
		}
		for row := 0; row < 7; row++ {
			line := g[row]
			for col := 0; col < len(line); col++ {
				if line[col] == '1' {
					set(img, cx+col, y+row, c)
				}
			}
		}
		cx += 6
	}
}
