package main

import (
	"fmt"
	"log"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// Stepped-tone distortion test: for each level, one short tone per frequency.
// A frequency (and all lower ones) is dropped once THD or compression passes the limit.

const (
	toneLen, toneGap = 0.40, 0.08 // s
	thdLimit         = 10.0       // %
	compLimit        = 2.0        // dB
	syncHz           = 1000.0
)

func parseList(s string) (v []float64) {
	for _, p := range strings.Split(s, ",") {
		x, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			log.Fatal(err)
		}
		v = append(v, x)
	}
	return
}

// amp is the Hann-windowed amplitude of y at f.
func amp(y []float64, f float64) float64 {
	var re, im, w float64
	for i, v := range y {
		h := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(len(y)))
		s, c := math.Sincos(2 * math.Pi * f * float64(i) / rate)
		re, im, w = re+h*v*c, im+h*v*s, w+h
	}
	return 2 * math.Hypot(re, im) / w
}

func runTHD(tmp string, freqs, levels []float64) error {
	cf, cd, err := loadCal(*calF)
	if err != nil {
		return err
	}
	step := int((toneLen + toneGap) * rate)
	ref := map[float64]float64{}
	fmt.Println(" level   freq  fund dB  comp dB   THD %    H2 %    H3 %  noise %")
	for _, lv := range levels {
		if len(freqs) == 0 {
			break
		}
		seq := append([]float64{syncHz}, freqs...)
		x := make([]float64, step*len(seq))
		n, fade := int(toneLen*rate), rate/50
		for t, f := range seq {
			a := math.Pow(10, lv/20)
			if t == 0 {
				a = math.Pow(10, -20.0/20) // sync tone stays quiet
			}
			for i := 0; i < n; i++ {
				e := math.Min(1, float64(min(i, n-1-i))/float64(fade))
				x[t*step+i] = a * (0.5 - 0.5*math.Cos(math.Pi*e)) * math.Sin(2*math.Pi*f*float64(i)/rate)
			}
		}
		wav := filepath.Join(tmp, "t.wav")
		if err := writeWav(wav, x); err != nil {
			return err
		}
		y, err := record(wav, filepath.Join(tmp, "t.raw"))
		if err != nil {
			return err
		}
		// sync: 20 ms blocks at syncHz, first one above half of the sync tone level
		blk, hop := rate/50, rate/500
		var env []float64
		for i := 0; i+blk < len(y); i += hop {
			env = append(env, amp(y[i:i+blk], syncHz))
		}
		start := -1
		noise := amp(y[:rate/5], syncHz)
		for i := 0; i+100 < len(env); i++ {
			if env[i] > 10*noise && env[i] > 1e-4 && env[i+100] > env[i]*0.5 { // sustained 200 ms
				start = i * hop
				break
			}
		}
		if start < 0 {
			return fmt.Errorf("sync tone not found")
		}
		drop := 0.0
		for t, f := range freqs {
			b := start + (t+1)*step + rate*8/100
			w := int(0.26 * rate)
			if b+w > len(y) {
				return fmt.Errorf("recording too short")
			}
			seg, quiet := y[b:b+w], y[:w]
			at := func(s []float64, k int) float64 {
				return amp(s, f*float64(k)) / math.Pow(10, interp(cf, cd, f*float64(k))/20)
			}
			fund := at(seg, 1)
			var h, nz, h2, h3 float64
			for k := 2; k <= 8; k++ {
				a, q := at(seg, k), at(quiet, k)
				h, nz = h+a*a, nz+q*q
				if k == 2 {
					h2 = a
				} else if k == 3 {
					h3 = a
				}
			}
			db := 20 * math.Log10(fund)
			if _, ok := ref[f]; !ok {
				ref[f] = db - lv
			}
			comp := lv + ref[f] - db
			thd := 100 * math.Sqrt(math.Max(0, h-nz)) / fund
			mark := ""
			if thd > thdLimit || comp > compLimit {
				mark, drop = "  <- limit", math.Max(drop, f)
			}
			fmt.Printf("%6.0f %6.0f %8.1f %8.1f %7.2f %7.2f %7.2f %8.2f%s\n", lv, f, db, comp, thd,
				100*h2/fund, 100*h3/fund, 100*math.Sqrt(nz)/fund, mark)
		}
		var keep []float64
		for _, f := range freqs {
			if f > drop {
				keep = append(keep, f)
			}
		}
		freqs = keep
	}
	return nil
}
