// Command present-diag is the ADR-080 presentation timing diagnostic.
//
// Without a subcommand it runs the workload: a 3,000-row table whose 20th row
// animates at display refresh cadence. Built with -tags ambi_metrics and run
// with AMBI_PROFILE it records frame, acquire, queue and screen-presentation
// latencies; on macOS AMBI_PRESENT_PROBE adds the section 10 probe.
//
// "present-diag run" is the unattended driver (section 10): it builds the
// workload, runs rounds of the inline and threaded executors in a random
// order within each round, each until a frame count, and summarizes every
// run with profile-summary. See runDriver.
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/ui"
)

type diagConfig struct {
	rows      int
	activeRow int
	duration  time.Duration
	frames    int
	width     float32
	height    float32
	imagesOut string
}

func defaultDiagConfig() diagConfig {
	return diagConfig{
		rows:      3000,
		activeRow: 19, // 0-based index for 20th row
		duration:  4 * time.Second,
		width:     960,
		height:    720,
	}
}

func parseDiagFlags(args []string) (diagConfig, error) {
	cfg := defaultDiagConfig()
	fs := flag.NewFlagSet("present-diag", flag.ContinueOnError)
	fs.IntVar(&cfg.rows, "rows", cfg.rows, "number of table rows")
	active1Based := cfg.activeRow + 1
	fs.IntVar(&active1Based, "active-row", active1Based, "1-based row animated every frame")
	fs.DurationVar(&cfg.duration, "duration", cfg.duration, "run duration before exiting (0 runs until closed or -frames)")
	fs.IntVar(&cfg.frames, "frames", 0, "quit after this many frames (0: no limit)")
	fs.StringVar(&cfg.imagesOut, "images-out", "", "write loaded runtime image paths to this file before exiting")
	if err := fs.Parse(args); err != nil {
		return diagConfig{}, err
	}
	if cfg.frames < 0 {
		return diagConfig{}, fmt.Errorf("frames must be >= 0, got %d", cfg.frames)
	}
	if cfg.rows < 1 {
		return diagConfig{}, fmt.Errorf("rows must be >= 1, got %d", cfg.rows)
	}
	if active1Based < 1 || active1Based > cfg.rows {
		return diagConfig{}, fmt.Errorf("active-row %d out of [1, %d]", active1Based, cfg.rows)
	}
	cfg.activeRow = active1Based - 1
	return cfg, nil
}

type tableDiagView struct {
	cfg    diagConfig
	rowIDs []string
	labels []string
	pulse  ui.Animated[float32]
	// frames counts Render runs: the pulse rebuilds the view every frame.
	frames int
	quit   func()
}

func newTableDiagView(cfg diagConfig) *tableDiagView {
	rowIDs := make([]string, cfg.rows)
	labels := make([]string, cfg.rows)
	for i := range cfg.rows {
		n := strconv.Itoa(i + 1)
		rowIDs[i] = "row-" + n
		labels[i] = "Row " + n + " | static telemetry cell"
	}
	return &tableDiagView{
		cfg:    cfg,
		rowIDs: rowIDs,
		labels: labels,
	}
}

func (v *tableDiagView) Render(cx *ui.Cx) ui.Element {
	v.frames++
	if v.cfg.frames > 0 && v.frames == v.cfg.frames+1 && v.quit != nil {
		v.quit()
	}
	v.pulse.Loop(cx, ui.Timing{Duration: time.Second, Easing: ui.Linear}, 0, 100)
	barW := 40 + v.pulse.Value(cx)

	list := ui.Div().ID("table").Column().Grow(1).Basis(0).MinHeight(0).OverflowScroll().Padding(12)
	for i := 0; i < v.cfg.rows; i++ {
		row := ui.Div().ID(v.rowIDs[i]).Row().Height(24).Shrink(0).AlignItems(ui.Center).PaddingX(8).
			Child(ui.Text(v.labels[i]).Width(240).Shrink(0))
		if i == v.cfg.activeRow {
			row.Background(ui.RGB(0x1e293b)).
				Child(ui.Text(fmt.Sprintf("%5.1f", barW)).ID("active-readout").Width(56)).
				Child(ui.Div().ID("active-bar").Width(barW).Height(12).Radius(3).Background(ui.RGB(0x38bdf8)))
		} else {
			row.Child(ui.Div().Width(40).Height(12).Radius(3).Background(ui.RGB(0x334155)))
		}
		list.Child(row)
	}
	return ui.Div().ID("root").Column().WidthFull().HeightFull().Background(ui.RGB(0x0f172a)).TextColor(ui.RGB(0xf8fafc)).
		Child(ui.Text("ambi presentation diagnostic (3000-row table, row 20 live)").Padding(12).Bold()).
		Child(list)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "run" {
		os.Exit(runDriver(os.Args[2:]))
	}
	cfg, err := parseDiagFlags(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "present-diag:", err)
		os.Exit(2)
	}
	view := newTableDiagView(cfg)
	err = ui.Run(ui.AppOptions{}, func(app *ui.App) {
		view.quit = func() { app.Post(app.Quit) }
		app.OpenWindow(ui.WindowOptions{
			Title:  "ambi present-diag",
			Width:  cfg.width,
			Height: cfg.height,
		}, view)
		if cfg.duration > 0 {
			time.AfterFunc(cfg.duration, func() { app.Post(app.Quit) })
		}
	})
	if cfg.imagesOut != "" {
		if werr := writeLoadedImages(cfg.imagesOut); werr != nil {
			fmt.Fprintln(os.Stderr, "present-diag: images-out:", werr)
			if err == nil {
				err = werr
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
