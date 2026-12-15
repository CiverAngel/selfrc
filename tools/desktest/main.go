//go:build windows

// desktest is a developer tool: it shares the screen for a few seconds and
// writes what came out as a fragmented MP4 (playable in a browser), plus
// numbers on stdout. It never touches the mouse or keyboard.
//
//	go run ./tools/desktest -o out.mp4 -max 1920 -sec 3
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"selfrc/internal/desktop"
	"selfrc/internal/fmp4"
	"selfrc/internal/h264"
)

func main() {
	out := flag.String("o", "desktest.mp4", "output file")
	maxSize := flag.Int("max", 1920, "long side of the video")
	sec := flag.Int("sec", 3, "seconds to record")
	fps := flag.Int("fps", 30, "frames per second")
	rate := flag.Int("rate", 4_000_000, "bit rate")
	display := flag.Int("display", -1, "display index (-1: primary)")
	list := flag.Bool("list", false, "list displays and exit")
	flag.Parse()

	desktop.SetDPIAware()
	ds, err := desktop.Displays()
	if err != nil {
		fmt.Println("displays:", err)
	}
	for _, d := range ds {
		fmt.Printf("display %d %q at %d,%d size %dx%d primary=%v\n", d.Index, d.Name, d.X, d.Y, d.W, d.H, d.Primary)
	}
	if *list {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*sec)*time.Second)
	defer cancel()
	t0 := time.Now()
	s, err := desktop.Start(ctx, desktop.Options{Display: *display, MaxSize: *maxSize, BitRate: *rate, MaxFPS: *fps, Logf: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }})
	if err != nil {
		fmt.Println("start:", err)
		os.Exit(1)
	}
	fmt.Println("started in", time.Since(t0).Round(time.Millisecond))
	go func() {
		<-ctx.Done()
		s.Close()
	}()

	f, err := os.Create(*out)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	defer f.Close()
	var (
		frames, keys, bytes int
		seq                 uint32
		haveInit            bool
		first               time.Time
	)
	for {
		p, err := s.ReadPacket()
		if err != nil {
			break
		}
		if p.Config {
			sps, pps, err := h264.ParamSets(p.Data)
			if err != nil {
				fmt.Println("config:", err)
				continue
			}
			info, err := h264.ParseSPS(sps)
			if err != nil {
				fmt.Println("sps:", err)
				continue
			}
			fmt.Printf("config: %dx%d %s\n", info.Width, info.Height, info.CodecString())
			if !haveInit {
				init, _ := fmp4.Init(info.Width, info.Height, sps, pps)
				f.Write(init)
				haveInit = true
			}
			continue
		}
		if first.IsZero() {
			first = time.Now()
			fmt.Println("first frame after", first.Sub(t0).Round(time.Millisecond))
		}
		frames++
		bytes += len(p.Data)
		if p.Key {
			keys++
		}
		if !haveInit {
			continue
		}
		seq++
		ts := uint64(time.Since(first) / (time.Second / fmp4.Timescale))
		f.Write(fmp4.Fragment(seq, ts, uint32(fmp4.Timescale/(*fps)), p.Key, h264.ToAVCC(p.Data)))
	}
	el := time.Since(first).Seconds()
	fmt.Printf("frames %d (key %d), %d KB, %.1f fps, %.0f kbps\n", frames, keys, bytes/1024, float64(frames)/el, float64(bytes*8)/el/1000)
}
