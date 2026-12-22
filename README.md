# Better speakers on the Dell XPS 15 9520 under Linux

The internal speakers of this laptop sound thin under Linux. Part of the reason is electrical: with the stock
routing, **the woofers lose most of their bass**. This repo moves the woofers to another DAC of the audio codec,
then corrects the result with an EQ fitted from microphone measurements (miniDSP UMIK-1).

![Before / after](docs/before-after.svg)

| Relative to the 300 Hz–10 kHz average | Before | After |
|---|---|---|
| 160 Hz | −29.7 dB | −16.9 dB |
| 200 Hz | −19.7 dB | −8.7 dB |
| 250 Hz | −13.7 dB | −5.2 dB |
| 315 Hz | −6.4 dB | +0.2 dB |
| 1.6 kHz (peak) | +5.0 dB | +0.8 dB |
| 12.5 kHz (peak) | +3.9 dB | −1.9 dB |

It is still a laptop: there is very little below about 150 Hz. The EQ needs headroom, so the maximum volume is
roughly 6–7 dB lower than without it.

## Is it for my machine?

Developed and tested on **one** XPS 15 9520: Realtek ALC289, subsystem `0x10280b19`, kernel 6.18 LTS, PipeWire with
WirePlumber. `xps-woofer-dac` refuses to run on any other codec or subsystem ID. Check yours:

```sh
grep -E 'Codec|Subsystem' /proc/asound/card*/codec#0
```

> **Warning:** this makes small drivers play more bass than the stock setup does. The stock filter may be a deliberate
> protection by Dell; I don't know. The distortion test below looked fine, but it used short tones, not hours of loud
> music. Start at a moderate volume. Use at your own risk.

## What is wrong

The codec drives two pairs of speakers:

| Codec pin | ALSA control | Speakers | DAC with the stock kernel |
|---|---|---|---|
| `0x14` | `Speaker` | tweeters | `0x02` |
| `0x17` | `Bass Speaker` | woofers | `0x02` |

Muting one pair at a time shows the problem:

![Bass loss](docs/bass-loss.svg)

The woofers alone play bass. Switch the tweeters on and the bass drops: about −7 dB at 200 Hz, −12 dB at 160 Hz,
−19 dB at 100 Hz (that last value is close to the noise).

It is not acoustic cancellation: the tweeters play 20 dB or more below the woofers at these frequencies, far too little
to cancel them. It does not depend on the order of the tests or on the level. So a high-pass is applied somewhere in the
codec or the amplifier when both pins share DAC `0x02`. I have not found where.

## The fix, part 1: woofers on DAC 0x03

Pin `0x17` can take its signal from DAC `0x02`, `0x03` or `0x06`. The kernel restricts it to `0x02` on this model.
Selecting `0x03` brings the bass back:

![DAC 0x02 vs 0x03](docs/dac02-vs-dac03.svg)

Two pieces keep it working:

- **`xps-woofer-dac`** (root, once at boot) sends the HDA verb `0x17 0x701 1`. It also appends it to the codec's sysfs
  `init_verbs`, which the kernel replays when it re-initialises the codec, for example after suspend.
- **`xps-eq-auto`** (user service) keeps the ALSA `Headphone` volume at 0 dB while the speakers are active. DAC `0x03`
  is normally the headphone DAC, and PipeWire turns it off in speaker mode, which would silence the woofers.

The headphone output keeps its own mute, and ALSA `Master` drives both DACs, so the normal volume control works as before.

**Side effect:** around 2 kHz, where woofers and tweeters overlap, a dip appears at some positions (−11 dB in the chart
above). It moves with the microphone and is only about 2 dB on the 6-position average, so the EQ does not try to fill it.

## The fix, part 2: a measured EQ

1. Log sweeps, left then right, at 6 microphone positions around the head, with the raw speakers.
2. Level-match and power-average the 6 responses (1/6 octave smoothing).
3. Fit 9 peaking filters to a target that falls 0.7 dB per octave above 500 Hz. Boost is limited to about 6 dB, and
   frequencies that change a lot between positions count less.
4. Add a 120 Hz high-pass to protect the woofers, and lower the input so boosts cannot clip.

The first chart combines the 6 measured positions with the *computed* EQ response. This one is measured with the EQ
running, at a single position:

![EQ measured](docs/eq-measured.svg)

The EQ is a WirePlumber *smart filter*, inserted only in front of the internal analog output. Bluetooth, HDMI and USB
are untouched. The 3.5 mm jack shares that output, so `xps-eq-auto` switches the EQ off when headphones are plugged in.

## Optional: Harman target

![Harman target](docs/harman.svg)

`xps-eq profile harman` uses the same measurements, fitted to the average in-room preference of the Harman listening
tests (Olive 2013): +6.6 dB below 105 Hz and −2.4 dB above 2.5 kHz. I took these values from
[Archimago's article](https://archimago.blogspot.com/2026/07/room-target-curves-then-now-and-options.html), not from the
original paper. Boost is allowed up to about 9 dB.

These speakers cannot produce the bass shelf. What you get is about 2.5 dB more at 150–250 Hz than `umik`, almost the
same treble, and about 3 dB less maximum volume. At the one position where I measured both, the deviation from the
Harman target above 300 Hz is the same for the two profiles (2.5 and 2.4 dB rms; 3.3 without EQ).

## Optional: Harman+ (virtual bass and dynamics)

![Harman+](docs/harman-plus.svg)

The chart adds the `harman` → `harman+` gain, measured at one mic position, to the 6-position average of the previous
chart: a single position has deep interference dips that hide the result. Below 150 Hz the `harman` measurement is close
to the noise, so the gain shown there is approximate.

This one makes the biggest audible difference. It works like the speaker processing of phones, and uses the same
building blocks as [asahi-audio](https://github.com/AsahiLinux/asahi-audio) on MacBooks:

1. **Virtual bass:** [Bankstown](https://github.com/chadmed/bankstown) adds harmonics of the 40–150 Hz range. A 60 Hz note
   also comes out at 120, 180 and 240 Hz, and the ear fills in the missing note.
2. **Harman EQ** with 6 dB less headroom, so everything plays 6 dB louder.
3. **Compressor below 500 Hz and a limiter** (LSP plugins) hold the peaks that no longer fit.

At −20 dBFS, compared with `harman`: about +6 dB everywhere, and +9 to +10.5 dB from 120 to 200 Hz. At −4 dBFS the
compressor brings the bass back to 0–3 dB above `harman`, with 4 to 8 % THD between 200 and 630 Hz (3 to 6.5 % for
`harman`).

Virtual bass is a trick: too much of it makes male voices thick. Adjust `amt` on the `pbass` line (0 = none), then run
`xps-eq profile harman+` again. The two channels are compressed independently.

## Distortion

Short tones at rising level, stopped when total harmonic distortion (THD) passes 10 %. Values at −5 dBFS:

| Tone | THD, DAC 0x02 | THD, DAC 0x03 | Extra output on 0x03 |
|---|---|---|---|
| 160 Hz | 1.1 % | 6.2 % | +11.5 dB |
| 200 Hz | 1.7 % | 3.7 % | +6 dB |
| 250 Hz | 3.3 % | 6.4 % | +2 dB |
| 315 Hz | 2.4 % | 2.1 % | +1 dB |
| 400 Hz | 7.2 % | 11.2 % | ≈ 0 |
| 630 Hz | 9.5 % | 11.0 % | ≈ 0 |

Most of the extra bass distortion comes from playing louder: at equal loudness the two routings are close (160 Hz: 2.1 %
on `0x02`, 1.4 % on `0x03`; 200 Hz: 1.8 % and 2.6 %). From 125 to 315 Hz the output follows the input within 0.4 dB, so
the woofers were not saturating. The 400 and 630 Hz difference is unexplained; there was one run per DAC. Bass above
−5 dBFS was not tested on `0x03`. Full results: `data/distortion/`.

## Install

Needs Go, `alsa-utils`, `pactl`, `pw-cli`, and WirePlumber 0.5 or later (smart filters).

```sh
git clone https://github.com/mxbvn/xps15-9520-linux-speakers && cd xps15-9520-linux-speakers
go build -o build/ ./cmd/...

# 1. woofer routing (root)
sudo install -m755 build/xps-woofer-dac /usr/local/bin/
sudo install -m644 systemd/xps-woofer-dac.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now xps-woofer-dac

# 2. EQ and port follower (user)
mkdir -p ~/.local/bin ~/.config/systemd/user ~/.config/pipewire/pipewire.conf.d
install -m755 build/xps-eq-auto bin/xps-eq ~/.local/bin/
install -m644 systemd/xps-eq-auto.service ~/.config/systemd/user/
install -m644 pipewire/60-xps-speaker-eq.conf ~/.config/pipewire/pipewire.conf.d/
systemctl --user daemon-reload
systemctl --user restart pipewire pipewire-pulse wireplumber   # running apps may need a restart to get sound back
systemctl --user enable --now xps-eq-auto
```

Install both parts: the EQ was fitted for the new routing, and without `xps-eq-auto` the woofers may be silent.
`~/.local/bin` must be in your `PATH`.

Optional, for Harman+: install the LSP plugins (`lsp-plugins-lv2` on Arch), build Bankstown (needs Rust), and use the
other conf file. To save CPU it only contains `harman+` (active) and `flat`; the base conf has the other profiles.

```sh
git clone --depth 1 -b 1.1.0 https://github.com/chadmed/bankstown build/bankstown
(cd build/bankstown && cargo build --release --locked &&
  install -Dm755 target/release/libbankstown.so ~/.lv2/bankstown.lv2/bankstown.so &&
  install -m644 bankstown.ttl manifest.ttl LICENSE ~/.lv2/bankstown.lv2/)
install -m644 pipewire/harman-plus/60-xps-speaker-eq.conf ~/.config/pipewire/pipewire.conf.d/
systemctl --user restart pipewire pipewire-pulse wireplumber
```

If a plugin is missing, PipeWire skips the whole filter: the sound works, without any EQ.

Check, then compare by ear without any interruption:

```sh
sudo xps-woofer-dac status      # "index 1" = DAC 0x03
xps-eq profile flat             # no EQ
xps-eq profile umik             # measured EQ (default of the base conf)
xps-eq profile harman           # measured EQ, Harman target: more bass, less maximum volume
xps-eq profile harman+          # Harman+, only with the harman-plus conf
```

The base conf also includes two other profiles: `manual` (a first attempt by ear) and `windows` (the static part of the Windows EQ, see
[THIRD_PARTY.md](THIRD_PARTY.md)). Both were made for the stock routing.

### Uninstall

```sh
sudo systemctl disable --now xps-woofer-dac      # back to DAC 0x02 immediately
systemctl --user disable --now xps-eq-auto
rm ~/.config/pipewire/pipewire.conf.d/60-xps-speaker-eq.conf
systemctl --user restart pipewire pipewire-pulse wireplumber
```

## Measure your own

With a UMIK-1 and its calibration file (other microphones: set `-source`). Set a moderate volume first.

```sh
xps-eq profile flat
build/xps-measure -ch LR -cal umik.txt -o p1.csv     # repeat at several positions: p2.csv, p3.csv...
build/xps-fit p*.csv                                 # prints the filter nodes for the PipeWire conf
build/xps-fit -harman -boost 9 -prefix h p*.csv      # same for the harman profile
xps-eq profile umik
build/xps-measure -cal umik.txt -thd 125,160,200,250,315,400,630    # distortion: loud tones
```

Paste the nodes over the lines with the same names in the conf (`u*` or `h*`), then run `xps-eq profile umik` (or `harman`): it applies them
live. `go run ./cmd/xps-plot` redraws the charts from `data/`.

Do not toggle the `Speaker` or `Bass Speaker` ALSA switches while PipeWire uses the card: it reads them as a mute and
silences the whole output. To test one pair alone, set the card profile to `off` and use `xps-measure -alsa plughw:0,0`.

## Limits

- CPU: with the Harman+ conf, PipeWire uses about 3.5 % of one core during playback, against 0.5 % without any filter. All
  the profiles of a conf run in parallel, so removing unused ones saves CPU.
- One laptop, one room, one microphone session. Another unit may differ a little.
- Reboot, suspend/resume and plugging headphones in and out were tested.

## Credits and licence

Windows EQ parameters: [kai-luni/xps15-9520-linux-audio](https://github.com/kai-luni/xps15-9520-linux-audio), which
rebuilds the Windows processing as an LV2 plugin.
Harman+ relies on [Bankstown](https://github.com/chadmed/bankstown) (MIT) and [LSP plugins](https://lsp-plug.in/), and follows
the design of [asahi-audio](https://github.com/AsahiLinux/asahi-audio). None of them is included here. Tools, measurements and text made with the help of Claude Code. MIT licence.
