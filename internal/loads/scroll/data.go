package scroll

import (
	"math/rand/v2"
	"strconv"
	"strings"
)

// file is a row of the list load: a file browser entry whose display
// strings are formatted once, as a browser formats them when it reads a
// directory.
type file struct {
	name, kind, size, modified string
	icon                       uint8
	badge                      uint8 // 0: none, else index+1 into badges
}

var (
	words = [...]string{"alpha", "amber", "atlas", "birch", "cedar", "cobalt", "delta", "ember",
		"fable", "garnet", "harbor", "indigo", "juniper", "kestrel", "lumen", "maple",
		"nectar", "onyx", "pepper", "quartz", "raven", "sable", "tundra", "umber",
		"velvet", "willow", "xenon", "yarrow", "zephyr", "basalt", "coral", "dune"}
	kinds = [...]struct{ ext, kind string }{
		{".go", "Go source"}, {".md", "Markdown"}, {".png", "PNG image"}, {".json", "JSON"},
		{".txt", "Plain text"}, {"", "Folder"}, {".svg", "SVG image"}, {".csv", "CSV table"},
	}
	badges = [...]string{"modified", "new", "conflict", "shared"}
)

func newFiles(seed uint64, n int) []file {
	r := rand.New(rand.NewPCG(seed, 0x66696c6573))
	files := make([]file, n)
	var b []byte
	for i := range files {
		k := r.IntN(len(kinds))
		b = append(b[:0], words[r.IntN(len(words))]...)
		b = append(b, '-')
		b = append(b, words[r.IntN(len(words))]...)
		b = append(b, '-')
		b = appendPadded(b, i, 5, '0')
		b = append(b, kinds[k].ext...)
		f := file{name: string(b), kind: kinds[k].kind, icon: uint8(k)}
		if kinds[k].ext == "" {
			f.size = "--"
		} else {
			f.size = formatSize(r.Int64N(1 << 26))
		}
		f.modified = formatDate(r.IntN(3 * 360 * 24 * 60))
		if r.IntN(6) == 0 {
			f.badge = uint8(1 + r.IntN(len(badges)))
		}
		files[i] = f
	}
	return files
}

func formatSize(n int64) string {
	switch {
	case n < 1<<10:
		return strconv.FormatInt(n, 10) + " B"
	case n < 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KB"
	default:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
	}
}

// formatDate formats a time minutes after the start of 2023, in a calendar
// of 30-day months that is good enough for a load.
func formatDate(minutes int) string {
	day := minutes / (24 * 60)
	b := strconv.AppendInt(nil, int64(2023+day/360), 10)
	b = append(b, '-')
	b = appendPadded(b, day%360/30+1, 2, '0')
	b = append(b, '-')
	b = appendPadded(b, day%30+1, 2, '0')
	b = append(b, ' ')
	b = appendPadded(b, minutes/60%24, 2, '0')
	b = append(b, ':')
	b = appendPadded(b, minutes%60, 2, '0')
	return string(b)
}

// appendPadded appends v left-padded with pad to width digits.
func appendPadded(b []byte, v, width int, pad byte) []byte {
	var digits [20]byte
	d := strconv.AppendInt(digits[:0], int64(v), 10)
	for range width - len(d) {
		b = append(b, pad)
	}
	return append(b, d...)
}

// severity is a log line's level.
type severity uint8

const (
	sevDebug severity = iota
	sevInfo
	sevWarn
	sevError
)

func (l severity) String() string { return [...]string{"DEBUG", "INFO", "WARN", "ERROR"}[l] }

// logText is the log of the log load. Its lines are one string, so a line
// is a substring and the log holds no pointers for the collector to scan.
type logText struct {
	text   string
	starts []uint32 // line i is text[starts[i]:starts[i+1]]
	levels []severity
}

var (
	hosts    = [...]string{"api-01", "api-02", "api-03", "worker-1", "worker-2", "edge-eu", "edge-us", "db-proxy"}
	services = [...]string{"billing", "search", "auth", "orders", "inventory", "mailer"}
	tables   = [...]string{"orders", "events", "sessions", "invoices", "audit_log"}
	paths    = [...]string{"/v1/orders/", "/v1/users/", "/v2/search?q=", "/v1/invoices/", "/healthz?probe="}
	statuses = [...]int64{200, 200, 200, 304, 404, 500}
)

func newLog(seed uint64, lines int) *logText {
	r := rand.New(rand.NewPCG(seed, 0x6c6f67))
	l := &logText{starts: make([]uint32, lines+1), levels: make([]severity, lines)}
	var sb strings.Builder
	sb.Grow(lines * 72)
	clock := 9 * 3600 * 1000 // ms since midnight
	var b []byte
	for i := range lines {
		l.starts[i] = uint32(sb.Len())
		clock += r.IntN(40)
		var level severity
		switch p := r.IntN(100); {
		case p < 30:
			level = sevDebug
		case p < 90:
			level = sevInfo
		case p < 97:
			level = sevWarn
		default:
			level = sevError
		}
		l.levels[i] = level
		b = appendClock(b[:0], clock)
		b = append(b, ' ')
		b = append(b, hosts[r.IntN(len(hosts))]...)
		b = append(b, ' ')
		switch r.IntN(5) {
		case 0:
			b = append(b, "GET "...)
			b = append(b, paths[r.IntN(len(paths))]...)
			b = strconv.AppendInt(b, int64(r.IntN(1_000_000)), 10)
			b = append(b, " status="...)
			b = strconv.AppendInt(b, statuses[r.IntN(len(statuses))], 10)
			b = append(b, " took="...)
			b = strconv.AppendInt(b, int64(r.IntN(900)), 10)
			b = append(b, "ms"...)
		case 1:
			b = append(b, "cache miss key=user:"...)
			b = strconv.AppendInt(b, int64(r.IntN(100_000)), 10)
			b = append(b, " shard="...)
			b = strconv.AppendInt(b, int64(r.IntN(64)), 10)
		case 2:
			b = append(b, "retrying upstream "...)
			b = append(b, services[r.IntN(len(services))]...)
			b = append(b, " attempt="...)
			b = strconv.AppendInt(b, int64(1+r.IntN(5)), 10)
			b = append(b, " backoff="...)
			b = strconv.AppendInt(b, int64(50*(1+r.IntN(20))), 10)
			b = append(b, "ms"...)
		case 3:
			b = append(b, "flushed "...)
			b = strconv.AppendInt(b, int64(r.IntN(50_000)), 10)
			b = append(b, " rows to "...)
			b = append(b, tables[r.IntN(len(tables))]...)
			b = append(b, " in "...)
			b = strconv.AppendInt(b, int64(r.IntN(2000)), 10)
			b = append(b, "ms"...)
		default:
			b = append(b, "session "...)
			b = strconv.AppendUint(b, r.Uint64()>>16, 16)
			b = append(b, " expired for user u"...)
			b = strconv.AppendInt(b, int64(r.IntN(100_000)), 10)
		}
		// A fifth of the lines carry a trace context too long for the
		// window, so they are truncated.
		if r.IntN(5) == 0 {
			b = append(b, " trace="...)
			b = strconv.AppendUint(b, r.Uint64(), 16)
			b = append(b, " span="...)
			b = strconv.AppendUint(b, r.Uint64()>>32, 16)
			b = append(b, " baggage=tenant:"...)
			b = append(b, words[r.IntN(len(words))]...)
			b = append(b, ",region:"...)
			b = append(b, hosts[r.IntN(len(hosts))]...)
			b = append(b, ",release:2026."...)
			b = strconv.AppendInt(b, int64(r.IntN(52)), 10)
		}
		sb.Write(b)
	}
	l.starts[lines] = uint32(sb.Len())
	l.text = sb.String()
	return l
}

func (l *logText) len() int { return len(l.levels) }

func (l *logText) line(i int) string { return l.text[l.starts[i]:l.starts[i+1]] }

func appendClock(b []byte, ms int) []byte {
	b = appendPadded(b, ms/3_600_000%24, 2, '0')
	b = append(b, ':')
	b = appendPadded(b, ms/60_000%60, 2, '0')
	b = append(b, ':')
	b = appendPadded(b, ms/1000%60, 2, '0')
	b = append(b, '.')
	return appendPadded(b, ms%1000, 3, '0')
}
