// xps-measure plays a log sweep on a sink, records it with a measurement mic (UMIK-1)
// and writes the calibrated magnitude response (48 points/octave CSV: freq,dB,noise dB).
//
//	xps-measure -ch L -cal umik.txt -o left.csv
//
// It measures whatever the EQ path currently does: use `xps-eq profile flat` for the raw speakers.
package main

import (
	"bufio"
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"math"
	"math/cmplx"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const rate = 48000

var (
	sink   = flag.String("sink", "alsa_output.pci-0000_00_1f.3.analog-stereo", "sink to play on")
	source = flag.String("source", "alsa_input.usb-miniDSP_Ltd._UMIK-1_1-00.mono-fallback", "measurement mic")
	alsa   = flag.String("alsa", "", "play with aplay on this ALSA device instead of the sink (card profile must be off)")
	play   = flag.String("play", "", "shell command that plays the WAV given on stdin, e.g. ssh HOST aplay -q -")
	f1     = flag.Float64("f1", 30, "sweep start, Hz (reported from 4/3 of it)")
	post   = flag.Float64("post", 0.7, "recording time after playback, s")
	calF   = flag.String("cal", "", "mic calibration file")
	ch     = flag.String("ch", "B", "channel: L, R, B (both) or LR (left then right, power averaged)")
	pre    = flag.Float64("pre", 2.5, "silence before the sweep, s")
	level  = flag.Float64("level", -14, "sweep peak level, dBFS")
	dur    = flag.Float64("dur", 5, "sweep duration, s")
	winMs  = flag.Float64("win", 250, "IR window after the direct sound, ms")
	smooth = flag.Float64("smooth", 6, "smoothing, 1/N octave")
	out    = flag.String("o", "", "output CSV")
	thd    = flag.String("thd", "", "distortion test instead of a sweep: tone frequencies, e.g. 125,160,200")
	levels = flag.String("levels", "-20,-14,-8,-5,-2", "tone levels for -thd, dBFS, ascending")
	irOut  = flag.String("ir", "", "also write the IR around the peak (text, ms value)")
)

func fft(a []complex128, inv bool) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for l := 2; l <= n; l <<= 1 {
		s := -2 * math.Pi / float64(l)
		if inv {
			s = -s
		}
		tw := make([]complex128, l/2)
		for k := range tw {
			tw[k] = cmplx.Rect(1, s*float64(k))
		}
		for i := 0; i < n; i += l {
			for k := 0; k < l/2; k++ {
				u, v := a[i+k], a[i+k+l/2]*tw[k]
				a[i+k], a[i+k+l/2] = u+v, u-v
			}
		}
	}
	if inv {
		for i := range a {
			a[i] /= complex(float64(n), 0)
		}
	}
}

func sweep() []float64 {
	n := int(*dur * rate)
	const f2 = 21000.0
	amp := math.Pow(10, *level/20)
	k := math.Log(f2 / *f1)
	x := make([]float64, n)
	fade := rate / 20
	for i := range x {
		t := float64(i) / rate
		x[i] = amp * math.Sin(2*math.Pi**f1**dur/k*(math.Exp(t*k / *dur)-1))
		if i < fade {
			x[i] *= 0.5 - 0.5*math.Cos(math.Pi*float64(i)/float64(fade))
		}
		if r := n - 1 - i; r < fade/10 {
			x[i] *= 0.5 - 0.5*math.Cos(math.Pi*float64(r)/float64(fade/10))
		}
	}
	return x
}

// lrShift is the delay of the right sweep in LR mode (0.4 s gap).
func lrShift(x []float64) int { return len(x) + rate*2/5 }

func writeWav(path string, x []float64) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	total := len(x)
	if *ch == "LR" {
		total = lrShift(x) + len(x)
	}
	if *play != "" {
		total += rate // some remote chains (CamillaDSP) drop the tail when the stream closes
	}
	size := uint32(total * 8)
	w.WriteString("RIFF")
	binary.Write(w, binary.LittleEndian, 36+size)
	w.WriteString("WAVEfmt ")
	binary.Write(w, binary.LittleEndian, struct {
		Len            uint32
		Fmt, Ch        uint16
		Rate, ByteRate uint32
		Align, Bits    uint16
	}{16, 3, 2, rate, rate * 8, 8, 32})
	w.WriteString("data")
	binary.Write(w, binary.LittleEndian, size)
	at := func(i int) float32 {
		if i < 0 || i >= len(x) {
			return 0
		}
		return float32(x[i])
	}
	for i := 0; i < total; i++ {
		l, r := at(i), at(i)
		if *ch == "LR" {
			r = at(i - lrShift(x))
		}
		if *ch == "L" {
			r = 0
		}
		if *ch == "R" {
			l = 0
		}
		binary.Write(w, binary.LittleEndian, [2]float32{l, r})
	}
	return w.Flush()
}

func record(wav, raw string) ([]float64, error) {
	rec := exec.Command("pw-record", "--target", *source, "--rate", "48000", "--channels", "1", "--format", "f32", "--raw", raw)
	rec.Stderr = os.Stderr
	if err := rec.Start(); err != nil {
		return nil, err
	}
	time.Sleep(time.Duration(*pre * float64(time.Second))) // mic start-up pop, then silence for the noise floor
	cmd := exec.Command("pw-play", "--target", *sink, wav)
	if *alsa != "" {
		cmd = exec.Command("aplay", "-q", "-D", *alsa, wav)
	}
	if *play != "" {
		f, err := os.Open(wav)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		cmd = exec.Command("sh", "-c", *play)
		cmd.Stdin = f
	}
	cmd.Stderr = os.Stderr
	perr := cmd.Run()
	time.Sleep(time.Duration(*post * float64(time.Second)))
	rec.Process.Signal(syscall.SIGINT)
	rec.Wait()
	if perr != nil {
		return nil, perr
	}
	b, err := os.ReadFile(raw)
	if err != nil {
		return nil, err
	}
	y := make([]float64, len(b)/4)
	for i := range y {
		y[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:])))
	}
	if len(y) < 2*rate {
		return nil, fmt.Errorf("recording too short (%d samples)", len(y))
	}
	y = y[rate:] // drop the mic start-up pop
	var lp1, lp2 float64
	a := 1 - math.Exp(-2*math.Pi*15/rate)
	for i, v := range y { // 15 Hz high-pass (two poles): room rumble, DC
		lp1 += a * (v - lp1)
		v -= lp1
		lp2 += a * (v - lp2)
		y[i] = v - lp2
	}
	return y, nil
}

func loadCal(path string) (f, db []float64, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	for _, l := range strings.Split(string(b), "\n") {
		p := strings.Fields(l)
		if len(p) < 2 {
			continue
		}
		x, e1 := strconv.ParseFloat(p[0], 64)
		y, e2 := strconv.ParseFloat(p[1], 64)
		if e1 == nil && e2 == nil {
			f, db = append(f, x), append(db, y)
		}
	}
	return f, db, nil
}

func interp(xs, ys []float64, x float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	if x <= xs[0] {
		return ys[0]
	}
	for i := 1; i < len(xs); i++ {
		if x <= xs[i] {
			t := math.Log(x/xs[i-1]) / math.Log(xs[i]/xs[i-1])
			return ys[i-1] + t*(ys[i]-ys[i-1])
		}
	}
	return ys[len(ys)-1]
}

// deconv returns the circular impulse response y/x.
func deconv(y, x []float64, n int) []float64 {
	Y, X := make([]complex128, n), make([]complex128, n)
	for i := 0; i < n && i < len(y); i++ {
		Y[i] = complex(y[i], 0)
	}
	for i, v := range x {
		X[i] = complex(v, 0)
	}
	fft(Y, false)
	fft(X, false)
	var mx float64
	for k := 0; k < n; k++ {
		f := float64(min(k, n-k)) * rate / float64(n)
		if f > 100 && f < 10000 {
			mx = math.Max(mx, real(X[k]*cmplx.Conj(X[k]))*f/100) // sweep power is 1/f
		}
	}
	for k := range Y {
		p := real(X[k] * cmplx.Conj(X[k]))
		Y[k] *= cmplx.Conj(X[k]) / complex(p+mx*1e-6, 0)
	}
	fft(Y, true)
	h := make([]float64, n)
	for i := range h {
		h[i] = real(Y[i])
	}
	return h
}

// response: windowed spectrum power, smoothed 1/N octave, at the given freqs (dB).
func response(h []float64, peak int, freqs []float64) []float64 {
	n := 1 << 16
	a := make([]complex128, n)
	pre, post := rate*5/1000, int(*winMs*rate/1000)
	for i := -pre; i < post; i++ {
		w := 1.0
		if i < 0 {
			w = 0.5 + 0.5*math.Cos(math.Pi*float64(i)/float64(pre))
		} else if i > post/2 {
			w = 0.5 + 0.5*math.Cos(math.Pi*float64(i-post/2)/float64(post-post/2))
		}
		a[(i+n)%n] = complex(w*h[((peak+i)%len(h)+len(h))%len(h)], 0)
	}
	fft(a, false)
	cum := make([]float64, n/2+1)
	for k := 0; k < n/2; k++ {
		cum[k+1] = cum[k] + real(a[k]*cmplx.Conj(a[k]))
	}
	r := make([]float64, len(freqs))
	s := math.Pow(2, 0.5 / *smooth)
	for i, f := range freqs {
		lo := int(f / s * float64(n) / rate)
		hi := min(int(f*s*float64(n)/rate)+1, n/2)
		r[i] = 10 * math.Log10((cum[hi]-cum[lo])/float64(hi-lo)+1e-20)
	}
	return r
}

func main() {
	log.SetFlags(0)
	flag.Parse()
	x := sweep()
	tmp, err := os.MkdirTemp("", "xps-measure")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	if *thd != "" {
		if err := runTHD(tmp, parseList(*thd), parseList(*levels)); err != nil {
			log.Print(err)
		}
		return
	}
	wav := filepath.Join(tmp, "s.wav")
	if err := writeWav(wav, x); err != nil {
		log.Fatal(err)
	}
	y, err := record(wav, filepath.Join(tmp, "r.raw"))
	if err != nil {
		log.Fatal(err)
	}
	peakIn := 0.0
	for _, v := range y {
		peakIn = math.Max(peakIn, math.Abs(v))
	}
	n := 1
	for n < len(y)+len(x) {
		n <<= 1
	}
	h := deconv(y, x, n)
	pk := rate // the sweep starts > 1 s after the trimmed start
	for i := rate; i < len(y); i++ {
		if math.Abs(h[i]) > math.Abs(h[pk]) {
			pk = i
		}
	}
	// noise: same window, taken where no sweep energy can land (start of the recording)
	noisePk := rate / 2
	var freqs []float64
	for f := math.Min(40, *f1*4/3); f <= 20000; f *= math.Pow(2, 1.0/48) {
		freqs = append(freqs, f)
	}
	r, nz := response(h, pk, freqs), response(h, noisePk, freqs)
	if *ch == "LR" {
		// the strongest peak is either channel: the other one is one shift away
		s := lrShift(x)
		other := pk + s
		if e := func(c int) (v float64) {
			for i := c - 100; i < c+100; i++ {
				if i >= 0 && i < len(y) {
					v = math.Max(v, math.Abs(h[i]))
				}
			}
			return
		}; e(pk-s) > e(pk+s) {
			other = pk - s
		}
		r2 := response(h, other, freqs)
		var d float64
		for i := range r {
			if freqs[i] > 300 && freqs[i] < 10000 {
				d += (r[i] - r2[i]) * float64(1-2*b2i(other < pk))
			}
			r[i] = 10 * math.Log10((math.Pow(10, r[i]/10)+math.Pow(10, r2[i]/10))/2)
		}
		log.Printf("L-R mean 300 Hz-10 kHz: %+.1f dB", d/(48*math.Log2(10000.0/300)))
	}
	var cf, cd []float64
	if *calF != "" {
		if cf, cd, err = loadCal(*calF); err != nil {
			log.Fatal(err)
		}
	}
	for i, f := range freqs {
		c := interp(cf, cd, f)
		r[i] -= c
		nz[i] -= c
	}
	log.Printf("ch=%s rec=%.1fs mic peak=%.1f dBFS, IR peak at %.4f s (%.1f dB over IR rms)", *ch, float64(len(y))/rate,
		20*math.Log10(peakIn), float64(pk)/rate, crest(h, pk))
	if *out != "" {
		var b strings.Builder
		b.WriteString("freq,db,noise\n")
		for i, f := range freqs {
			fmt.Fprintf(&b, "%.2f,%.3f,%.3f\n", f, r[i], nz[i])
		}
		if err := os.WriteFile(*out, []byte(b.String()), 0o644); err != nil {
			log.Fatal(err)
		}
	}
	if *irOut != "" {
		var b strings.Builder
		for i := -rate / 200; i < rate/10; i++ {
			fmt.Fprintf(&b, "%.4f %.6g\n", float64(i)*1000/rate, h[((pk+i)%n+n)%n])
		}
		os.WriteFile(*irOut, []byte(b.String()), 0o644)
	}
	for f := math.Min(50, *f1*4/3); f <= 20000; f *= math.Pow(2, 1.0/3) {
		fmt.Printf("%6.0f Hz %7.1f dB  noise %7.1f\n", f, interp(freqs, r, f), interp(freqs, nz, f))
	}
}

func crest(h []float64, pk int) float64 {
	var s float64
	for _, v := range h {
		s += v * v
	}
	return 20 * math.Log10(math.Abs(h[pk])/math.Sqrt(s/float64(len(h))))
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
