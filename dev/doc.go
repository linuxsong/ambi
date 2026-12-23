// Package dev provides the black-box headless testing harness and inspection
// APIs for ambi applications.
//
// In M1.2, this package exposes headless window creation, frame pumping,
// pipeline counters, incremental oracle verification, and 5-dimensional
// read-only node inspection backed by core's headlessCore through
// internal/corebridge without leaking internal types in the public API.
package dev
