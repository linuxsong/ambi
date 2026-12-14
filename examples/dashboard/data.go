package main

import (
	"math"
	"math/rand/v2"
	"time"
)

// Status classes, in pie order.
var classes = []string{"2xx", "3xx", "4xx", "5xx"}

// Endpoints, in bar order.
var endpoints = []string{"/api/orders", "/api/users", "/api/search", "/api/pay", "/api/login", "/healthz"}

// logThreshold is the alerting threshold of the log volume, in lines per minute.
const logThreshold = 1000

// Metrics is one hour of per-minute service metrics.
type Metrics struct {
	Times []time.Time // start of each minute
	// QPS[c][i] is the request rate of status class c during minute i.
	QPS           [][]float64
	P50, P95, P99 []float64 // latency in milliseconds
	// Errors[e][c][i] is the number of class c (0: 4xx, 1: 5xx) responses of
	// endpoint e during minute i.
	Errors [][2][]float64
	Logs   []float64 // log lines per minute
}

// Generate returns deterministic metrics for the hour ending at end: the
// same seed always gives the same values. Minutes 38 to 46 are an incident
// (5xx burst on /api/pay, slow p99, log spike).
func Generate(end time.Time, seed uint64) *Metrics {
	const n = 60
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	m := &Metrics{QPS: make([][]float64, len(classes)), Errors: make([][2][]float64, len(endpoints))}
	for c := range m.QPS {
		m.QPS[c] = make([]float64, n)
	}
	for e := range m.Errors {
		m.Errors[e] = [2][]float64{make([]float64, n), make([]float64, n)}
	}
	start := end.Add(-n * time.Minute)
	weights4 := []float64{0.25, 0.3, 0.2, 0.1, 0.13, 0.02}
	weights5 := []float64{0.3, 0.15, 0.2, 0.25, 0.08, 0.02}
	for i := range n {
		m.Times = append(m.Times, start.Add(time.Duration(i)*time.Minute))
		incident := i >= 38 && i <= 46
		// Incident intensity: ramps up, peaks at minute 42, ramps down.
		k := 0.0
		if incident {
			k = 1 - math.Abs(float64(i-42))/5
		}
		total := 1200 + 180*math.Sin(2*math.Pi*float64(i)/60) + r.NormFloat64()*35
		shares := []float64{0.86, 0.07, 0.05, 0.02}
		shares[3] += 0.14 * k
		shares[0] -= 0.14 * k
		for c := range classes {
			m.QPS[c][i] = math.Round(total*shares[c]*(1+r.NormFloat64()*0.03)*10) / 10
		}
		p50 := 38 + r.NormFloat64()*3 + 20*k
		p95 := p50 + 55 + r.NormFloat64()*8 + 120*k
		p99 := p95 + 60 + r.NormFloat64()*12 + 260*k
		m.P50 = append(m.P50, math.Round(p50))
		m.P95 = append(m.P95, math.Round(p95))
		m.P99 = append(m.P99, math.Round(p99))
		w5 := weights5
		if incident {
			w5 = []float64{0.08, 0.04, 0.05, 0.8, 0.02, 0.01}
		}
		for e := range endpoints {
			m.Errors[e][0][i] = math.Round(m.QPS[2][i] * 60 * weights4[e] * (1 + r.NormFloat64()*0.1))
			m.Errors[e][1][i] = math.Round(m.QPS[3][i] * 60 * w5[e] * (1 + r.NormFloat64()*0.1))
		}
		m.Logs = append(m.Logs, math.Round(total*0.6+r.NormFloat64()*40+900*k))
	}
	return m
}

// TotalQPS returns the request rate of every minute, of one status class
// (index into classes) or of all classes (-1).
func (m *Metrics) TotalQPS(class int) []float64 {
	out := make([]float64, len(m.Times))
	for c := range classes {
		if class >= 0 && c != class {
			continue
		}
		for i, v := range m.QPS[c] {
			out[i] += v
		}
	}
	return out
}

// ErrorRate returns the share of 4xx and 5xx responses of every minute, in percent.
func (m *Metrics) ErrorRate() []float64 {
	total := m.TotalQPS(-1)
	out := make([]float64, len(total))
	for i := range out {
		out[i] = (m.QPS[2][i] + m.QPS[3][i]) / total[i] * 100
	}
	return out
}

// Index returns the minute nearest to t, clamped to the data.
func (m *Metrics) Index(t time.Time) int {
	i := int(math.Round(t.Sub(m.Times[0]).Minutes()))
	return max(0, min(len(m.Times)-1, i))
}
