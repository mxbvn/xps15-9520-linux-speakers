// xps-eq-auto keeps the XPS speaker EQ only on the internal speakers.
//
// The 3.5 mm jack and the speakers share one ALSA sink (different ports), so the
// WirePlumber smart filter would also colour wired headphones. This daemon follows
// the sink's active port (via `pactl subscribe`) and sets the filter-chain controls
// live with `pw-cli set-param`: speaker port -> values from the EQ conf file,
// any other port -> flat. No PipeWire restart, no audio gap.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var (
	sinkName   = flag.String("sink", "alsa_output.pci-0000_00_1f.3.analog-stereo", "ALSA sink shared by speakers and jack")
	filterNode = flag.String("node", "effect_input.xps_speaker_eq", "filter-chain capture node name")
	eqPort     = flag.String("port", "analog-output-speaker", "port that gets the EQ")
	confPath   = flag.String("conf", os.ExpandEnv("$HOME/.config/pipewire/pipewire.conf.d/60-xps-speaker-eq.conf"), "EQ conf (source of speaker values)")
	wooferCtl  = flag.String("woofer-ctl", "Headphone", "ALSA volume of the woofers' DAC (0x03, see xps-woofer-dac), kept at 0 dB on the speaker port; empty = off")
	alsaCard   = flag.String("card", "PCH", "ALSA card of -woofer-ctl")
	once       = flag.Bool("once", false, "apply once for the current port and exit")
)

// flat selects the dry path of the conf's `mix` node (Gain 1 = dry, 2 = manual EQ, 3 = Windows EQ, 4 = UMIK-1 EQ, 5 = Harman target, 6 = Harman+).
var flat = map[string]float64{"mix:Gain 1": 1, "mix:Gain 2": 0, "mix:Gain 3": 0, "mix:Gain 4": 0, "mix:Gain 5": 0, "mix:Gain 6": 0}

var (
	nodeRe = regexp.MustCompile(`name\s*=\s*(\w+)\s.*control\s*=\s*\{([^}]*)\}`)
	ctlRe  = regexp.MustCompile(`"([^"]+)"\s*=\s*(-?[0-9.]+)`)
)

// speakerParams reads `control = { "Key" = value ... }` of each one-line node in the conf.
func speakerParams() (map[string]float64, error) {
	data, err := os.ReadFile(*confPath)
	if err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		m := nodeRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		for _, c := range ctlRe.FindAllStringSubmatch(m[2], -1) {
			var v float64
			fmt.Sscan(c[2], &v)
			out[m[1]+":"+c[1]] = v
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no controls found in %s", *confPath)
	}
	return out, nil
}

func activePort() (string, error) {
	out, err := exec.Command("pactl", "-f", "json", "list", "sinks").Output()
	if err != nil {
		return "", err
	}
	var sinks []struct {
		Name       string `json:"name"`
		ActivePort string `json:"active_port"`
	}
	if err := json.Unmarshal(out, &sinks); err != nil {
		return "", err
	}
	for _, s := range sinks {
		if s.Name == *sinkName {
			return s.ActivePort, nil
		}
	}
	return "", fmt.Errorf("sink %s not found", *sinkName)
}

func setParams(p map[string]float64) error {
	var b strings.Builder
	b.WriteString("{ params = [")
	for k, v := range p {
		fmt.Fprintf(&b, " %q %g", k, v)
	}
	b.WriteString(" ] }")
	out, err := exec.Command("pw-cli", "set-param", *filterNode, "Props", b.String()).CombinedOutput()
	if err != nil || strings.Contains(string(out), "Error") {
		return fmt.Errorf("pw-cli: %v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// openWooferDAC undoes PipeWire's "Headphone volume = off" on the speaker port: the woofers
// play from that DAC. The headphone pin has its own mute, Master still sets the level of both DACs.
func openWooferDAC() {
	if *wooferCtl == "" {
		return
	}
	out, err := exec.Command("amixer", "-c", *alsaCard, "sget", *wooferCtl).Output()
	if err != nil || strings.Count(string(out), "[100%]") == 2 {
		return
	}
	if out, err := exec.Command("amixer", "-q", "-c", *alsaCard, "sset", *wooferCtl, "100%").CombinedOutput(); err != nil {
		log.Printf("amixer: %v %s", err, strings.TrimSpace(string(out)))
		return
	}
	log.Print("woofer DAC opened")
}

var lastApplied string

func apply(force bool) {
	port, err := activePort()
	if err != nil {
		log.Print(err)
		return
	}
	mode := "flat"
	params := flat
	if port == *eqPort {
		openWooferDAC() // on every event: PipeWire closes it again on each port/profile activation
		mode = "eq"
		if params, err = speakerParams(); err != nil {
			log.Print(err)
			return
		}
	}
	if !force && mode == lastApplied {
		return
	}
	if err := setParams(params); err != nil {
		log.Print(err) // filter not loaded (e.g. `xps-eq off`): retried on next event
		lastApplied = ""
		return
	}
	lastApplied = mode
	log.Printf("port %s -> %s", port, mode)
}

func main() {
	flag.Parse()
	log.SetFlags(0)
	if *once {
		apply(true)
		return
	}
	for {
		watch()
		time.Sleep(2 * time.Second) // pipewire-pulse restarted: resubscribe
	}
}

// watch applies on start, then on every sink/card change, debounced.
func watch() {
	cmd := exec.Command("pactl", "subscribe")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		log.Print(err)
		return
	}
	if err := cmd.Start(); err != nil {
		log.Print(err)
		return
	}
	defer cmd.Wait()
	apply(true)

	// event value = force: a newly (re)loaded filter starts with conf values, whatever the port
	events := make(chan bool, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			l := sc.Text()
			if strings.Contains(l, "on sink #") || strings.Contains(l, "on card #") {
				select {
				case events <- strings.Contains(l, "'new'"):
				default:
				}
			}
		}
		close(events)
	}()
	for force := range events {
		time.Sleep(150 * time.Millisecond) // let the port switch settle
		for drained := false; !drained; {
			select {
			case f, ok := <-events:
				if !ok {
					return
				}
				force = force || f
			default:
				drained = true
			}
		}
		apply(force)
	}
}
