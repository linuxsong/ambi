package trading

import "strconv"

// The views format every cell from an integer, and each format below is
// one-to-one on its domain: a cell's text changes exactly when its integer
// does, which is what lets Step count changed cells without formatting.

// formatPrice formats a price in ticks of 0.01 ("123.45").
func formatPrice(ticks int64) string {
	var buf [24]byte
	return string(appendFixed(buf[:0], ticks))
}

// formatSigned formats a price difference in ticks with its sign ("+1.23",
// "-0.05", "0.00").
func formatSigned(ticks int64) string {
	var buf [24]byte
	b := buf[:0]
	if ticks > 0 {
		b = append(b, '+')
	}
	return string(appendFixed(b, ticks))
}

// formatPercent formats basis points as a signed percentage ("+1.23%").
func formatPercent(bps int64) string {
	var buf [24]byte
	b := buf[:0]
	if bps > 0 {
		b = append(b, '+')
	}
	return string(append(appendFixed(b, bps), '%'))
}

// appendFixed appends v/100 with two decimals.
func appendFixed(b []byte, v int64) []byte {
	if v < 0 {
		b = append(b, '-')
		v = -v
	}
	b = strconv.AppendInt(b, v/100, 10)
	return append(b, '.', byte('0'+v/10%10), byte('0'+v%10))
}

// formatCount formats a non-negative count with thousands separators
// ("1,234,567").
func formatCount(n int64) string {
	var buf [32]byte
	digits := strconv.AppendInt(buf[:0], n, 10)
	if len(digits) <= 3 {
		return string(digits)
	}
	var out [40]byte
	b := out[:0]
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b = append(b, ',')
		}
		b = append(b, c)
	}
	return string(b)
}

// formatSeconds formats seconds since midnight as "15:04:05".
func formatSeconds(s int64) string {
	var buf [16]byte
	return string(appendClock(buf[:0], s))
}

// formatMillis formats milliseconds since midnight as "15:04:05.000".
func formatMillis(ms int64) string {
	var buf [16]byte
	b := appendClock(buf[:0], ms/1000)
	ms %= 1000
	return string(append(b, '.', byte('0'+ms/100), byte('0'+ms/10%10), byte('0'+ms%10)))
}

func appendClock(b []byte, s int64) []byte {
	h, m := s/3600, s/60%60
	s %= 60
	return append(b, byte('0'+h/10%10), byte('0'+h%10), ':', byte('0'+m/10), byte('0'+m%10), ':', byte('0'+s/10), byte('0'+s%10))
}
