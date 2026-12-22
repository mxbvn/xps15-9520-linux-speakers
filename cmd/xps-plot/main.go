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
	"slices"
	"strconv"
	"strings"
)

const (
	// CSS classes, see style: each has a light and a dark colour.
	blue, orange, aqua = "s1", "s2", "s3"
	ink, muted         = "ink", "muted"
	grid, axis         = "grid", "axis"
	fMin, fMax         = 80.0, 16000.0
	W, H               = 960.0, 500.0
	L, R, T, B         = 64.0, 24.0, 104.0, 56.0
)

const style = `<style>
svg{--bg:#fff;--ink:#191919;--muted:#666;--grid:#e7e7e7;--axis:#c2c2c2;--s1:#257de0;--s2:#f47230;--s3:#00b894}
@media (prefers-color-scheme:dark){svg{--bg:#191919;--ink:#efefef;--muted:#9c9c9c;--grid:#303030;--axis:#474747;--s1:#338ced;--s2:#e76624;--s3:#00a888}}
</style>`

type curve struct{ f, db []float64 }

type series struct {
	name, color string
	c           curve
	dashed      bool
}

// view is the plotted range. smooth draws 1/3-octave curves over the faint measured ones,
// fill shades the area between the first two series.
type view struct {
	f0, lo, hi, step float64
	smooth, fill     bool
}

// smooth is a power average with a Gaussian window, 1/3 octave wide at half height.
func (c curve) smooth() curve {
	o := curve{f: c.f}
	for _, f := range c.f {
		var s, n float64
		for i, g := range c.f {
			w := math.Exp2(-math.Pow(6*math.Log2(g/f), 2))
			s, n = s+w*math.Pow(10, c.db[i]/10), n+w
		}
		o.db = append(o.db, 10*math.Log10(s/n))
	}
	return o
}

// plusGain adds the level difference between two measurements (b - a) to c. All share the same frequencies.
func (c curve) plusGain(a, b curve) curve {
	if len(a.f) != len(c.f) || len(b.f) != len(c.f) {
		log.Fatal("frequency grids differ")
	}
	o := c.shift(0)
	for i := range o.db {
		o.db[i] += b.db[i] - a.db[i]
	}
	return o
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

func chart(out, title, sub string, v view, ss []series) {
	lo, hi := v.lo, v.hi
	x := func(f float64) float64 { return L + (W-L-R)*math.Log(f/v.f0)/math.Log(fMax/v.f0) }
	y := func(d float64) float64 { return T + (H-T-B)*(hi-d)/(hi-lo) }
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	p(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %.0f %.0f" font-family="system-ui, -apple-system, 'Segoe UI', Helvetica, Arial, sans-serif" role="img" aria-label="%s">`, W, H, html.EscapeString(title))
	p("%s", style)
	p(`<rect width="%.0f" height="%.0f" style="fill:var(--bg)"/>`, W, H)
	p(`<text x="24" y="32" font-size="19" font-weight="600" style="fill:var(--%s)">%s</text>`, ink, html.EscapeString(title))
	p(`<text x="24" y="54" font-size="13" style="fill:var(--%s)">%s</text>`, muted, html.EscapeString(sub))
	lx := 24.0
	for _, s := range ss {
		dash := ""
		if s.dashed {
			dash = ` stroke-dasharray="6 4"`
		}
		p(`<line x1="%.0f" x2="%.0f" y1="78" y2="78" style="stroke:var(--%s)" stroke-width="3"%s/>`, lx, lx+24, s.color, dash)
		p(`<text x="%.0f" y="82.5" font-size="13" style="fill:var(--%s)">%s</text>`, lx+31, ink, html.EscapeString(s.name))
		lx += 31 + float64(len(s.name))*7.2 + 22
	}
	for d := lo; d <= hi; d += v.step {
		p(`<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" style="stroke:var(--%s)"/>`, L, W-R, y(d), y(d), grid)
		p(`<text x="%.0f" y="%.1f" font-size="12" text-anchor="end" style="fill:var(--%s)">%.0f</text>`, L-8, y(d)+4, muted, d)
	}
	for _, f := range []float64{100, 200, 500, 1000, 2000, 5000, 10000} {
		if f < v.f0 {
			continue
		}
		p(`<line x1="%.1f" x2="%.1f" y1="%.0f" y2="%.0f" style="stroke:var(--%s)"/>`, x(f), x(f), T, H-B, grid)
		l := fmt.Sprintf("%.0f", f)
		if f >= 1000 {
			l = fmt.Sprintf("%.0fk", f/1000)
		}
		p(`<text x="%.1f" y="%.0f" font-size="12" text-anchor="middle" style="fill:var(--%s)">%s</text>`, x(f), H-B+18, muted, l)
	}
	p(`<line x1="%.0f" x2="%.0f" y1="%.0f" y2="%.0f" style="stroke:var(--%s)"/>`, L, W-R, H-B, H-B, axis)
	p(`<text x="%.0f" y="%.0f" font-size="12" text-anchor="middle" style="fill:var(--%s)">Frequency (Hz)</text>`, (L+W-R)/2, H-16, muted)
	p(`<text transform="translate(18 %.0f) rotate(-90)" font-size="12" text-anchor="middle" style="fill:var(--%s)">Level (dB)</text>`, (T+H-B)/2, muted)
	p(`<clipPath id="c"><rect x="%.0f" y="%.0f" width="%.0f" height="%.0f"/></clipPath>`, L, T, W-L-R, H-T-B)
	points := func(c curve) (pts []string) {
		for i, f := range c.f {
			if f >= v.f0 && f <= fMax {
				pts = append(pts, fmt.Sprintf("%.1f,%.1f", x(f), y(c.db[i])))
			}
		}
		return
	}
	line := func(c curve, color, attr string) {
		p(`<polyline clip-path="url(#c)" fill="none" style="stroke:var(--%s)" %s stroke-linejoin="round" stroke-linecap="round" points="%s"/>`, color, attr, strings.Join(points(c), " "))
	}
	drawn := make([]curve, len(ss))
	for i, s := range ss {
		drawn[i] = s.c
		if v.smooth && !s.dashed {
			drawn[i] = s.c.smooth()
		}
	}
	if v.fill {
		pts, back := points(drawn[0]), points(drawn[1])
		slices.Reverse(back)
		p(`<polygon clip-path="url(#c)" style="fill:var(--%s)" fill-opacity="0.12" points="%s"/>`, ss[1].color, strings.Join(append(pts, back...), " "))
	}
	for i, s := range ss {
		switch {
		case s.dashed:
			line(drawn[i], s.color, `stroke-width="1.5" stroke-dasharray="6 4"`)
		case v.smooth:
			line(s.c, s.color, `stroke-width="1" stroke-opacity="0.3"`)
			line(drawn[i], s.color, `stroke-width="2.5"`)
		default:
			line(drawn[i], s.color, `stroke-width="2.2"`)
		}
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
		"Average of 6 mic positions, each curve level-matched. After = measured speakers + computed EQ response.", view{f0: fMin, lo: -40, hi: 10, step: 10},
		[]series{{"before: stock Linux", orange, before, false}, {"after: DAC 0x03 + EQ", blue, after, false}, tg})

	all := load("data/1-isolation/both.csv")
	m := -all.mean()
	chart("docs/bass-loss.svg", "The woofers lose their bass when the tweeters are switched on",
		"Stock routing, same signal and volume, one mic position. Below 80–100 Hz: mostly noise.", view{f0: fMin, lo: -60, hi: 10, step: 10},
		[]series{{"both on (normal use)", orange, all.shift(m), false},
			{"woofers only", blue, load("data/1-isolation/woofers-only.csv").shift(m), false},
			{"tweeters only", aqua, load("data/1-isolation/tweeters-only.csv").shift(m), false}})

	d2 := load("data/3-dac02-vs-dac03/dac02.csv")
	m = -d2.mean()
	chart("docs/dac02-vs-dac03.svg", "Moving the woofers to DAC 0x03 brings the bass back",
		"Raw speakers, no EQ, same signal and volume, one mic position.", view{f0: fMin, lo: -40, hi: 10, step: 10},
		[]series{{"woofers on DAC 0x02 (stock)", orange, d2.shift(m), false},
			{"woofers on DAC 0x03", blue, load("data/3-dac02-vs-dac03/dac03.csv").shift(m), false}})

	chart("docs/eq-measured.svg", "The EQ, checked with the microphone",
		"Woofers on DAC 0x03, one mic position, each curve level-matched. Both curves are measured.", view{f0: fMin, lo: -40, hi: 10, step: 10},
		[]series{{"without EQ", orange, load("data/4-final-dac03/raw.csv").norm(), false},
			{"with EQ", blue, load("data/4-final-dac03/eq.csv").norm(), false}, tg})

	hm := addEQ(average("data/4-final-dac03/r*.csv"), conf, "h")
	chart("docs/harman.svg", "Harman target: more bass, but the bass shelf is out of reach",
		"6 mic positions averaged, plus computed EQ. Level-matched. Bold: 1/3-octave smoothing, faint: unsmoothed.",
		view{f0: 120, lo: -25, hi: 10, step: 5, smooth: true, fill: true},
		[]series{{"umik profile", blue, after, false}, {"harman profile", aqua, hm, false},
			{"Harman target", muted, harman(), true}})

	// One mic position has deep interference dips: apply the gain measured there to the 6-position average.
	plus := hm.plusGain(load("data/6-harman-plus/harman.csv"), load("data/6-harman-plus/harman-plus.csv"))
	chart("docs/harman-plus.svg", "Harman+: more bass and more volume from the same speakers",
		"harman = previous chart. harman+ = harman + gain measured at -20 dBFS, one mic position. Same volume setting, 1/3-octave smoothing.",
		view{f0: 120, lo: -25, hi: 15, step: 5, smooth: true, fill: true},
		[]series{{"harman", aqua, hm, false}, {"harman+", orange, plus, false}})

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
