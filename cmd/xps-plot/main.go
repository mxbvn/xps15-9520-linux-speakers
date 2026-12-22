// xps-plot draws the README charts (docs/*.svg) from data/ and the PipeWire conf.
//
//	go run ./cmd/xps-plot
package main

import (
	"fmt"
	"html"
	"log"
	"math"
	"math/cmplx"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	blue, orange, aqua = "#257de0", "#f47230", "#00b894"
	ink, muted         = "#191919", "#666666"
	grid, axis         = "#e7e7e7", "#c2c2c2"
	fMin, fMax         = 80.0, 16000.0
	W, H               = 960.0, 500.0
	L, R, T, B         = 64.0, 24.0, 104.0, 56.0
)

type curve struct{ f, db []float64 }

type series struct {
	name, color string
	c           curve
	dashed      bool
}

func load(path string) (c curve) {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		var f, d, n float64
		if k, _ := fmt.Sscanf(l, "%f,%f,%f", &f, &d, &n); k == 3 {
			c.f, c.db = append(c.f, f), append(c.db, d)
		}
	}
	return
}

func (c curve) mean() float64 {
	var s, n float64
	for i, f := range c.f {
		if f > 300 && f < 10000 {
			s, n = s+c.db[i], n+1
		}
	}
	return s / n
}

func (c curve) shift(d float64) curve {
	o := curve{f: c.f}
	for _, v := range c.db {
		o.db = append(o.db, v+d)
	}
	return o
}

func (c curve) norm() curve { return c.shift(-c.mean()) }

// average is the power average of level-matched positions.
func average(pattern string) curve {
	files, _ := filepath.Glob(pattern)
	if len(files) == 0 {
		log.Fatal("no file: ", pattern)
	}
	var o curve
	for _, p := range files {
		c := load(p).norm()
		if o.f == nil {
			o = curve{c.f, make([]float64, len(c.f))}
		}
		for i, v := range c.db {
			o.db[i] += math.Pow(10, v/10) / float64(len(files))
		}
	}
	for i, v := range o.db {
		o.db[i] = 10 * math.Log10(v)
	}
	return o.norm()
}

// addEQ applies the computed response of one EQ of the conf (prefix u: uhpf, u0..u8; prefix h: Harman).
func addEQ(c curve, conf, prefix string) curve {
	b, err := os.ReadFile(conf)
	if err != nil {
		log.Fatal(err)
	}
	num := func(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }
	o := c.shift(0)
	pk := regexp.MustCompile(`name = `+prefix+`\d+ .*"Freq" = ([\d.]+) "Q" = ([\d.]+) "Gain" = ([-\d.]+)`).FindAllStringSubmatch(string(b), -1)
	hp := regexp.MustCompile(`name = ` + prefix + `hpf .*"Freq" = ([\d.]+)`).FindStringSubmatch(string(b))
	if len(pk) == 0 || hp == nil {
		log.Fatal("EQ nodes not found")
	}
	for i, f := range c.f {
		o.db[i] -= 10 * math.Log10(1+math.Pow(num(hp[1])/f, 4))
		z := cmplx.Rect(1, -2*math.Pi*f/48000)
		for _, m := range pk {
			w, a := 2*math.Pi*num(m[1])/48000, math.Pow(10, num(m[3])/40)
			al, k := math.Sin(w)/(2*num(m[2])), -2*math.Cos(w)
			p := func(x, y float64) complex128 { return complex(x, 0) + complex(k, 0)*z + complex(y, 0)*z*z }
			o.db[i] += 20 * math.Log10(cmplx.Abs(p(1+al*a, 1-al*a)/p(1+al/a, 1-al/a)))
		}
	}
	return o.norm()
}

func target() (c curve) {
	for f := 300.0; f <= 12000; f *= 1.02 {
		c.f, c.db = append(c.f, f), append(c.db, -0.7*math.Max(0, math.Log2(f/500)))
	}
	return c.norm()
}

// harman is the average in-room preference of Olive 2013: +6.6 dB below 105 Hz, -2.4 dB above 2.5 kHz.
func harman() (c curve) {
	shelf := func(f, f0, g float64) float64 {
		a := math.Pow(10, g/40)
		x := f / f0
		q := math.Sqrt(2*a) * x
		return 20 * math.Log10(a*math.Hypot(1-a*x*x, q)/math.Hypot(a-x*x, q))
	}
	for f := fMin; f <= fMax; f *= 1.02 {
		c.f, c.db = append(c.f, f), append(c.db, 6.6+shelf(f, 105, -6.6)+shelf(f, 2500, -2.4))
	}
	return c.norm()
}

func chart(out, title, sub string, lo, hi float64, ss []series) {
	x := func(f float64) float64 { return L + (W-L-R)*math.Log(f/fMin)/math.Log(fMax/fMin) }
	y := func(d float64) float64 { return T + (H-T-B)*(hi-d)/(hi-lo) }
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	p(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %.0f %.0f" font-family="system-ui, -apple-system, 'Segoe UI', Helvetica, Arial, sans-serif" role="img" aria-label="%s">`, W, H, html.EscapeString(title))
	p(`<rect width="%.0f" height="%.0f" fill="#ffffff"/>`, W, H)
	p(`<text x="24" y="32" font-size="19" font-weight="600" fill="%s">%s</text>`, ink, html.EscapeString(title))
	p(`<text x="24" y="54" font-size="13" fill="%s">%s</text>`, muted, html.EscapeString(sub))
	lx := 24.0
	for _, s := range ss {
		dash := ""
		if s.dashed {
			dash = ` stroke-dasharray="6 4"`
		}
		p(`<line x1="%.0f" x2="%.0f" y1="78" y2="78" stroke="%s" stroke-width="3"%s/>`, lx, lx+24, s.color, dash)
		p(`<text x="%.0f" y="82.5" font-size="13" fill="%s">%s</text>`, lx+31, ink, html.EscapeString(s.name))
		lx += 31 + float64(len(s.name))*7.2 + 22
	}
	for d := lo; d <= hi; d += 10 {
		p(`<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" stroke="%s"/>`, L, W-R, y(d), y(d), grid)
		p(`<text x="%.0f" y="%.1f" font-size="12" text-anchor="end" fill="%s">%.0f</text>`, L-8, y(d)+4, muted, d)
	}
	for _, f := range []float64{100, 200, 500, 1000, 2000, 5000, 10000} {
		p(`<line x1="%.1f" x2="%.1f" y1="%.0f" y2="%.0f" stroke="%s"/>`, x(f), x(f), T, H-B, grid)
		l := fmt.Sprintf("%.0f", f)
		if f >= 1000 {
			l = fmt.Sprintf("%.0fk", f/1000)
		}
		p(`<text x="%.1f" y="%.0f" font-size="12" text-anchor="middle" fill="%s">%s</text>`, x(f), H-B+18, muted, l)
	}
	p(`<line x1="%.0f" x2="%.0f" y1="%.0f" y2="%.0f" stroke="%s"/>`, L, W-R, H-B, H-B, axis)
	p(`<text x="%.0f" y="%.0f" font-size="12" text-anchor="middle" fill="%s">Frequency (Hz)</text>`, (L+W-R)/2, H-16, muted)
	p(`<text transform="translate(18 %.0f) rotate(-90)" font-size="12" text-anchor="middle" fill="%s">Level (dB)</text>`, (T+H-B)/2, muted)
	p(`<clipPath id="c"><rect x="%.0f" y="%.0f" width="%.0f" height="%.0f"/></clipPath>`, L, T, W-L-R, H-T-B)
	for _, s := range ss {
		var pts strings.Builder
		for i, f := range s.c.f {
			if f >= fMin && f <= fMax {
				fmt.Fprintf(&pts, "%.1f,%.1f ", x(f), y(s.c.db[i]))
			}
		}
		st := `stroke-width="2.2"`
		if s.dashed {
			st = `stroke-width="1.5" stroke-dasharray="6 4"`
		}
		p(`<polyline clip-path="url(#c)" fill="none" stroke="%s" %s stroke-linejoin="round" stroke-linecap="round" points="%s"/>`, s.color, st, strings.TrimSpace(pts.String()))
	}
	p(`</svg>`)
	if err := os.WriteFile(out, []byte(b.String()), 0o644); err != nil {
		log.Fatal(err)
	}
}

func main() {
	log.SetFlags(0)
	conf := "pipewire/60-xps-speaker-eq.conf"
	tg := series{"target", muted, target(), true}

	before, after := average("data/2-stock-dac02/p*.csv"), addEQ(average("data/4-final-dac03/r*.csv"), conf, "u")
	chart("docs/before-after.svg", "Before / after at the listening position",
		"Average of 6 mic positions, each curve level-matched. After = measured speakers + computed EQ response.", -40, 10,
		[]series{{"before: stock Linux", orange, before, false}, {"after: DAC 0x03 + EQ", blue, after, false}, tg})

	all := load("data/1-isolation/both.csv")
	m := -all.mean()
	chart("docs/bass-loss.svg", "The woofers lose their bass when the tweeters are switched on",
		"Stock routing, same signal and volume, one mic position. Below 80–100 Hz: mostly noise.", -60, 10,
		[]series{{"both on (normal use)", orange, all.shift(m), false},
			{"woofers only", blue, load("data/1-isolation/woofers-only.csv").shift(m), false},
			{"tweeters only", aqua, load("data/1-isolation/tweeters-only.csv").shift(m), false}})

	d2 := load("data/3-dac02-vs-dac03/dac02.csv")
	m = -d2.mean()
	chart("docs/dac02-vs-dac03.svg", "Moving the woofers to DAC 0x03 brings the bass back",
		"Raw speakers, no EQ, same signal and volume, one mic position.", -40, 10,
		[]series{{"woofers on DAC 0x02 (stock)", orange, d2.shift(m), false},
			{"woofers on DAC 0x03", blue, load("data/3-dac02-vs-dac03/dac03.csv").shift(m), false}})

	chart("docs/eq-measured.svg", "The EQ, checked with the microphone",
		"Woofers on DAC 0x03, one mic position, each curve level-matched. Both curves are measured.", -40, 10,
		[]series{{"without EQ", orange, load("data/4-final-dac03/raw.csv").norm(), false},
			{"with EQ", blue, load("data/4-final-dac03/eq.csv").norm(), false}, tg})

	hm := addEQ(average("data/4-final-dac03/r*.csv"), conf, "h")
	chart("docs/harman.svg", "Harman target: more bass, but the bass shelf is out of reach",
		"Average of 6 mic positions, level-matched: measured speakers + computed EQ response.", -40, 10,
		[]series{{"umik profile", blue, after, false}, {"harman profile", aqua, hm, false},
			{"Harman target", muted, harman(), true}})

	h := load("data/6-harman-plus/harman.csv")
	m = -h.mean()
	chart("docs/harman-plus.svg", "Harman+: more bass and more volume from the same speakers",
		"Measured at -20 dBFS, same volume setting, one mic position. Not level-matched. The gain shrinks at high level.", -30, 20,
		[]series{{"harman", orange, h.shift(m), false},
			{"harman+", blue, load("data/6-harman-plus/harman-plus.csv").shift(m), false}})

	at := func(c curve, f float64) float64 {
		for i := range c.f {
			if c.f[i] >= f {
				return c.db[i]
			}
		}
		return 0
	}
	for _, f := range []float64{125, 160, 200, 250, 315, 500, 1600, 12500} {
		log.Printf("%6.0f Hz  before %6.1f  after %6.1f", f, at(before, f), at(after, f))
	}
}
