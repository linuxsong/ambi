//go:build darwin && !ios && arm64

package darwin

import (
	"math"
	"runtime"
	"strings"
	"testing"

	"github.com/ebitengine/purego/objc"
)

func TestWebEvalResult(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	t.Run("null", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		withPool(func() {
			for _, value := range []objc.ID{0, send(class("NSNull"), "null")} {
				if got, err := webEvalResult(value); err != nil || got != "null" {
					t.Errorf("null result = %q, %v", got, err)
				}
			}
		})
	})
	t.Run("valid-fragments-and-containers", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		withPool(func() {
			numCls := class("NSNumber")
			dict := send(class("NSMutableDictionary"), "dictionary")
			send(dict, "setObject:forKey:", nsString("ok"), nsString("s"))
			send(dict, "setObject:forKey:", send(numCls, "numberWithDouble:", float64(1.5)), nsString("n"))
			arr := send(class("NSMutableArray"), "array")
			send(arr, "addObject:", send(numCls, "numberWithBool:", true))
			send(arr, "addObject:", send(class("NSNull"), "null"))
			for _, tc := range []struct {
				name  string
				value objc.ID
				want  string
			}{
				{"bool-true", send(numCls, "numberWithBool:", true), "true"},
				{"bool-false", send(numCls, "numberWithBool:", false), "false"},
				{"int", send(numCls, "numberWithLongLong:", int64(42)), "42"},
				{"float", send(numCls, "numberWithDouble:", float64(3.25)), "3.25"},
				{"string", nsString("hello"), `"hello"`},
				{"array", arr, "[true,null]"},
				{"dict", dict, `{"n":1.5,"s":"ok"}`},
			} {
				got, err := webEvalResult(tc.value)
				if err != nil {
					t.Errorf("%s: unexpected error %v (got %q)", tc.name, err, got)
					continue
				}
				if tc.name == "dict" {
					if got != `{"n":1.5,"s":"ok"}` && got != `{"s":"ok","n":1.5}` {
						t.Errorf("%s: got %q, want JSON object with keys n=1.5 and s=\"ok\"", tc.name, got)
					}
					continue
				}
				if got != tc.want {
					t.Errorf("%s: got (%q, %v), want (%q, nil)", tc.name, got, err, tc.want)
				}
			}
		})
	})
	t.Run("invalid-json-rejected-without-objc-exception", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		withPool(func() {
			numCls := class("NSNumber")
			nanNum := send(numCls, "numberWithDouble:", math.NaN())
			posInf := send(numCls, "numberWithDouble:", math.Inf(1))
			negInf := send(numCls, "numberWithDouble:", math.Inf(-1))
			decNaN := send(class("NSDecimalNumber"), "notANumber")
			date := send(class("NSDate"), "date")
			dataObj := send(class("NSData"), "data")
			plainObj := send(send(class("NSObject"), "alloc"), "init")
			defer send(plainObj, "release")

			makeArr := func(items ...objc.ID) objc.ID {
				arr := send(class("NSMutableArray"), "array")
				for _, item := range items {
					send(arr, "addObject:", item)
				}
				return arr
			}
			makeDict := func(key, val objc.ID) objc.ID {
				d := send(class("NSMutableDictionary"), "dictionary")
				send(d, "setObject:forKey:", val, key)
				return d
			}
			nestedDict := makeDict(nsString("outer"), makeArr(nanNum))

			for _, tc := range []struct {
				name  string
				value objc.ID
			}{
				{"top-nan", nanNum},
				{"top-pos-inf", posInf},
				{"top-neg-inf", negInf},
				{"top-decimal-nan", decNaN},
				{"top-nsdate", date},
				{"top-nsdata", dataObj},
				{"top-nsobject", plainObj},
				{"array-nan", makeArr(nanNum)},
				{"array-pos-inf", makeArr(posInf)},
				{"array-neg-inf", makeArr(negInf)},
				{"array-nsdate", makeArr(date)},
				{"dict-nan", makeDict(nsString("k"), nanNum)},
				{"dict-pos-inf", makeDict(nsString("k"), posInf)},
				{"dict-nsdate", makeDict(nsString("k"), date)},
				{"dict-non-string-key", makeDict(send(numCls, "numberWithInt:", 1), nsString("v"))},
				{"nested-dict-array-nan", nestedDict},
			} {
				got, err := webEvalResult(tc.value)
				if err == nil || got != "" {
					t.Errorf("%s: got (%q, %v), want empty result and error", tc.name, got, err)
				}
			}
		})
	})
	// Account for both JSON quotes. In the last case the limit falls one
	// byte into a three-byte UTF-8 character.
	for _, tc := range []struct {
		name   string
		fill   int
		suffix string
	}{
		{"cap", maxStringLength - 2, ""},
		{"cap+1", maxStringLength - 1, ""},
		{"multibyte", maxStringLength - 2, "界"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			withPool(func() {
				input := strings.Repeat("x", tc.fill) + tc.suffix
				got, err := webEvalResult(nsString(input))
				if len(input)+2 > maxStringLength {
					if err == nil || !strings.Contains(err.Error(), "64 MiB") || got != "" {
						t.Fatalf("oversize result: len=%d err=%v", len(got), err)
					}
					return
				}
				if err != nil || len(got) != maxStringLength || got[0] != '"' || got[len(got)-1] != '"' || got[1:len(got)-1] != input {
					t.Fatalf("incomplete result: len=%d err=%v", len(got), err)
				}
			})
		})
	}
}
