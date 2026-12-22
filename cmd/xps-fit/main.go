// xps-fit averages xps-measure CSVs (several mic positions) and fits a parametric EQ
// (PipeWire builtin biquads) to a gently falling target. Prints the conf nodes and links.
//
//	xps-fit [-n 9] [-boost 6] [-tilt 0.7] pos1.csv pos2.csv ...
package main

import (
	"flag"
	"fmt"
	"log"
	"math"
	"math/cmplx"
	"math/rand"
	"os"
	"strings"
)

const rate = 48000

var (
	nf     = flag.Int("n", 9, "number of peaking filters")
	boost  = flag.Float64("boost", 6, "max boost, dB")
	cut    = flag.Float64("cut", 12, "max cut, dB")
	tilt   = flag.Float64("tilt", 0.7, "target slope above 500 Hz, dB/octave down")
	harman = flag.Bool("harman", false, "Harman in-room target (Olive 2013 average: +6.6 dB below 105 Hz, -2.4 dB above 2.5 kHz) instead of -tilt")
	prefix = flag.String("prefix", "u", "node name prefix")
	hp     = flag.Float64("hp", 120, "protective high-pass, Hz")
)

type peq struct{ f, q, g float64 }

func z(f float64) complex128 { return cmplx.Rect(1, -2*math.Pi*f/rate) }

func (p peq) db(f float64) float64 {
	a, w := math.Pow(10, p.g/40), 2*math.Pi*p.f/rate
	al, c := math.Sin(w)/(2*p.q), -2*math.Cos(w)
	v := z(f)
	poly := func(b0, b1, b2 float64) complex128 {
		return complex(b0, 0) + complex(b1, 0)*v + complex(b2, 0)*v*v
	}
	return 20 * math.Log10(cmplx.Abs(poly(1+al*a, c, 1-al*a)/poly(1+al/a, c, 1-al/a)))
}

// shelfHi is a 2nd order (Butterworth-like) high shelf: 0 dB below f0, g dB above.
func shelfHi(f, f0, g float64) float64 {
	a := math.Pow(10, g/40)
	x := f / f0
	num := math.Hypot(1-a*x*x, math.Sqrt2*math.Sqrt(a)*x)
	den := math.Hypot(a-x*x, math.Sqrt2*math.Sqrt(a)*x)
	return 20 * math.Log10(a*num/den)
}

func harmanDB(f float64) float64 {
	return 6.6 + shelfHi(f, 105, -6.6) + shelfHi(f, 2500, -2.4)
}

func hpDB(f float64) float64 { // Butterworth, 2nd order
	r := math.Pow(*hp/f, 4)
	return -10 * math.Log10(1+r)
}

func load(path string) (fs, db []float64) {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n")[1:] {
		var f, d, n float64
		if c, _ := fmt.Sscanf(l, "%f,%f,%f", &f, &d, &n); c == 3 {
			fs, db = append(fs, f), append(db, d)
		}
	}
	return
}

func main() {
	log.SetFlags(0)
	flag.Parse()
	var fs, avg []float64
	var all [][]float64
	for _, p := range flag.Args() {
		f, d := load(p)
		var m, n float64
		for i := range f {
			if f[i] > 300 && f[i] < 10000 {
				m, n = m+d[i], n+1
			}
		}
		for i := range d {
			d[i] -= m / n
		}
		fs, all = f, append(all, d)
	}
	if len(all) == 0 {
		log.Fatal("no CSV given")
	}
	sd := make([]float64, len(fs))
	for i := range fs {
		var s, m, v float64
		for _, d := range all {
			s += math.Pow(10, d[i]/10)
			m += d[i]
		}
		m /= float64(len(all))
		for _, d := range all {
			v += (d[i] - m) * (d[i] - m)
		}
		sd[i] = math.Sqrt(v / float64(len(all)))
		avg = append(avg, 10*math.Log10(s/float64(len(all))))
	}
	target := func(f float64) float64 {
		if *harman {
			return harmanDB(f)
		}
		return -*tilt * math.Max(0, math.Log2(f/500))
	}
	var ref, n float64
	for i, f := range fs {
		if f > 400 && f < 10000 {
			ref, n = ref+avg[i]-target(f), n+1
		}
	}
	ref = ref/n - 0.5 // slightly below the mean: cut rather than boost
	want, wt := make([]float64, len(fs)), make([]float64, len(fs))
	for i, f := range fs {
		w := math.Max(-*cut, math.Min(*boost, ref+target(f)-avg[i]))
		if f < 220 { // no real output down there: fade the boost out
			w *= math.Max(0, math.Log2(f/110))
		}
		want[i] = w
		wt[i] = 1 / (1 + sd[i]*sd[i]/4) // trust less what changes with the position
		if f < 150 || f > 15000 {
			wt[i] *= 0.2
		}
	}
	cost := func(ps []peq) float64 {
		var e float64
		for i := 0; i < len(fs); i += 4 {
			var s float64
			for _, p := range ps {
				s += p.db(fs[i])
			}
			d := s - want[i]
			if d > 0 {
				d *= 1.3 // too much boost is worse than too little
			}
			e += wt[i] * d * d
		}
		for _, p := range ps {
			e += 0.02 * p.g * p.g
		}
		return e
	}
	rng := rand.New(rand.NewSource(1))
	var best []peq
	bc := math.Inf(1)
	for r := 0; r < 6; r++ {
		ps := make([]peq, *nf)
		for i := range ps {
			ps[i] = peq{180 * math.Pow(14000/180., (float64(i)+rng.Float64())/float64(*nf)), 1.5, 0}
		}
		c := cost(ps)
		step := 1.0
		for it := 0; it < 9000; it++ {
			step = math.Pow(0.03, float64(it)/9000)
			i := rng.Intn(*nf)
			old := ps[i]
			ps[i].f = math.Max(150, math.Min(15000, old.f*math.Exp(rng.NormFloat64()*0.3*step)))
			ps[i].q = math.Max(0.5, math.Min(5, old.q*math.Exp(rng.NormFloat64()*0.4*step)))
			ps[i].g = math.Max(-*cut, math.Min(*boost, old.g+rng.NormFloat64()*3*step))
			if nc := cost(ps); nc < c {
				c = nc
			} else {
				ps[i] = old
			}
		}
		if c < bc {
			bc, best = c, append([]peq(nil), ps...)
		}
	}
	for i := range best { // sort by frequency
		for j := i; j > 0 && best[j].f < best[j-1].f; j-- {
			best[j], best[j-1] = best[j-1], best[j]
		}
	}
	eq := func(f float64) (s float64) {
		for _, p := range best {
			s += p.db(f)
		}
		return s + hpDB(f)
	}
	mx := 0.0
	for _, f := range fs {
		mx = math.Max(mx, eq(f))
	}
	rms := func(g func(int) float64) float64 {
		var s, n float64
		for i, f := range fs {
			if f > 300 && f < 12000 {
				s, n = s+math.Pow(g(i)-ref, 2), n+1
			}
		}
		return math.Sqrt(s / n)
	}
	log.Printf("deviation from target 300 Hz-12 kHz: %.1f dB rms -> %.1f dB; max boost %.1f dB",
		rms(func(i int) float64 { return avg[i] - target(fs[i]) }),
		rms(func(i int) float64 { return avg[i] - target(fs[i]) + eq(fs[i]) }), mx)
	log.Print("  freq    raw  spread    eq  result target")
	for i := 0; i < len(fs); i += 16 {
		f := fs[i]
		log.Printf("%6.0f %6.1f %6.1f %6.1f %6.1f %6.1f", f, avg[i]-ref, sd[i], eq(f), avg[i]-ref+eq(f), target(f))
	}
	node := func(name, label, ctl string) {
		fmt.Printf("          { type = builtin name = %-6s label = %-12s control = { %s } }\n", name, label, ctl)
	}
	node(*prefix+"pre", "linear", fmt.Sprintf("\"Mult\" = %.3f", math.Pow(10, -(mx+0.3)/20)))
	node(*prefix+"hpf", "bq_highpass", fmt.Sprintf("\"Freq\" = %.1f \"Q\" = 0.707", *hp))
	for i, p := range best {
		node(fmt.Sprintf("%s%d", *prefix, i), "bq_peaking", fmt.Sprintf("\"Freq\" = %.1f \"Q\" = %.2f \"Gain\" = %.1f", p.f, p.q, p.g))
	}
}
