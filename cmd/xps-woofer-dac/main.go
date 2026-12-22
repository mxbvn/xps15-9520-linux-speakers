// xps-woofer-dac routes the XPS 15 9520 woofers (ALC289 pin 0x17) to DAC 0x03 instead of 0x02.
// On DAC 0x02 they lose their bass as soon as the tweeter pin is on (measured, see README).
//
//	xps-woofer-dac on|off|status     (root)
//
// on/off sends the verb now and appends it to the codec's init_verbs, which the kernel
// replays when the codec is re-initialised (system resume). Nothing survives a reboot.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	vendorID, subsystemID = "0x10ec0289", "0x10280b19"
	ioctlVerbWrite        = 0xC0084811
	pin                   = 0x17
)

func read(p string) string {
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

// findCodec returns the sysfs dir of the matching codec (hwC0D0 may be renumbered).
func findCodec() string {
	dirs, _ := filepath.Glob("/sys/class/sound/hwC*D*")
	for _, d := range dirs {
		if read(d+"/vendor_id") == vendorID && read(d+"/subsystem_id") == subsystemID {
			return d
		}
	}
	return ""
}

func verb(dev string, v, param uint32) (uint32, error) {
	f, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	a := [2]uint32{pin<<24 | v<<8 | param, 0}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ioctlVerbWrite, uintptr(unsafe.Pointer(&a))); e != 0 {
		return 0, e
	}
	return a[1], nil
}

func main() {
	log.SetFlags(0)
	cmd := "status"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var dir string
	for i := 0; i < 20; i++ { // at boot the codec may appear a bit later
		if dir = findCodec(); dir != "" || cmd == "status" {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if dir == "" {
		log.Fatal("ALC289 codec of the XPS 15 9520 not found")
	}
	dev := "/dev/snd/" + filepath.Base(dir)
	want := map[string]uint32{"off": 0, "on": 1} // index in the pin's list: 0x02 0x03 0x06
	if sel, ok := want[cmd]; ok {
		line := fmt.Sprintf("0x%02x 0x701 %d", pin, sel)
		// init_verbs is append-only and replayed in order: the last entry wins
		last := ""
		for _, l := range strings.Split(read(dir+"/init_verbs"), "\n") {
			var n, v, p uint32
			if c, _ := fmt.Sscanf(l, "%v %v %v", &n, &v, &p); c == 3 && n == pin && v == 0x701 {
				last = fmt.Sprintf("0x%02x 0x701 %d", n, p)
			}
		}
		if last != line && (last != "" || sel != 0) {
			if err := os.WriteFile(dir+"/init_verbs", []byte(line+"\n"), 0o644); err != nil {
				log.Fatal(err)
			}
		}
		if _, err := verb(dev, 0x701, sel); err != nil {
			log.Fatal(err)
		}
	} else if cmd != "status" {
		log.Fatal("usage: xps-woofer-dac on|off|status")
	}
	got, err := verb(dev, 0xf01, 0)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s: woofers on DAC index %d (0 = 0x02 stock, 1 = 0x03)\n", filepath.Base(dir), got)
	if w, ok := want[cmd]; ok && got != w {
		os.Exit(1)
	}
}
