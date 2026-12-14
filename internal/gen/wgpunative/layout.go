package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"go/format"
	"regexp"
	"strconv"
	"strings"
	"text/template"
)

type recordSpec struct {
	goName, cName, fields string
}

type constantSpec struct {
	goName, cName string
}

type fieldMeasurement struct {
	Name         string
	Offset, Size uint64
}

type recordMeasurement struct {
	Go, C          string
	Size           uint64
	MeasuredFields []fieldMeasurement
}

type constantMeasurement struct {
	Go, C string
	Value uint64
}

type layoutMeasurements struct {
	Version   string
	Code      uint32
	Records   []recordMeasurement
	Constants []constantMeasurement
}

//go:embed layout.go.tmpl
var layoutTemplateSource string

var layoutTemplate = template.Must(template.New("layout").Parse(layoutTemplateSource))

func parseFieldSpec(token string) (goName, cName string) {
	if goPart, cPart, ok := strings.Cut(token, ":"); ok {
		return goPart, cPart
	}
	return token, token
}

func layoutExpressions() []string {
	var expressions []string
	for _, r := range layoutRecords {
		expressions = append(expressions, "sizeof("+r.cName+")")
		for _, field := range strings.Fields(r.fields) {
			_, cField := parseFieldSpec(field)
			expressions = append(expressions,
				fmt.Sprintf("offsetof(%s,%s)", r.cName, cField),
				fmt.Sprintf("sizeof(((%s*)0)->%s)", r.cName, cField))
		}
	}
	for _, c := range layoutConstants {
		expressions = append(expressions, "(unsigned long long)("+c.cName+")")
	}
	return expressions
}

var valueLabel = regexp.MustCompile(`(?m)^_?values:`)
var assemblyValue = regexp.MustCompile(`^\s*\.(?:quad|xword)\s+(-?\d+)`)

func parseLayoutValues(asm []byte, expected int) ([]uint64, error) {
	label := valueLabel.FindIndex(asm)
	if label == nil {
		return nil, fmt.Errorf("assembly has no values label")
	}
	var values []uint64
	for _, line := range strings.Split(string(asm[label[1]:]), "\n") {
		match := assemblyValue.FindStringSubmatch(line)
		if match == nil {
			if len(values) > 0 {
				break
			}
			continue
		}
		literal := match[1]
		number, err := strconv.ParseUint(strings.TrimPrefix(literal, "-"), 10, 64)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(literal, "-") {
			number = -number
		}
		values = append(values, number)
	}
	if len(values) != expected {
		return nil, fmt.Errorf("got %d layout values, want %d", len(values), expected)
	}
	return values, nil
}

func generateLayout(h headers, stub string) ([]byte, error) {
	code, err := encodeVersion(h.version)
	if err != nil {
		return nil, err
	}
	expressions := layoutExpressions()
	source := "#include <stddef.h>\n#include <webgpu/wgpu.h>\nconst unsigned long long values[] = {\n" +
		strings.Join(expressions, ",\n") + "};\n"
	var reference []uint64
	for _, target := range layoutTargets {
		asm, err := h.clang(source, target, stub, "-S", "-o", "-")
		if err != nil {
			return nil, err
		}
		values, err := parseLayoutValues(asm, len(expressions))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", target, err)
		}
		if reference == nil {
			reference = values
			continue
		}
		for i, value := range values {
			if value != reference[i] {
				return nil, fmt.Errorf("%s: %s differs from %s (%d vs %d)", target, expressions[i], layoutTargets[0], value, reference[i])
			}
		}
	}

	result := layoutMeasurements{Version: h.version, Code: code}
	for _, spec := range layoutRecords {
		r := recordMeasurement{Go: spec.goName, C: spec.cName, Size: reference[0]}
		reference = reference[1:]
		for _, name := range strings.Fields(spec.fields) {
			goField, _ := parseFieldSpec(name)
			r.MeasuredFields = append(r.MeasuredFields, fieldMeasurement{goField, reference[0], reference[1]})
			reference = reference[2:]
		}
		result.Records = append(result.Records, r)
	}
	for i, spec := range layoutConstants {
		result.Constants = append(result.Constants, constantMeasurement{spec.goName, spec.cName, reference[i]})
	}
	var out bytes.Buffer
	if err := layoutTemplate.Execute(&out, result); err != nil {
		return nil, err
	}
	return format.Source(out.Bytes())
}
