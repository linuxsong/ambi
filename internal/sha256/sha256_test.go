package sha256_test

import (
	"bytes"
	stdsha256 "crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/sha256"
)

func TestSum256MatchesStdlibAndNISTVectors(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{name: "empty", data: nil, want: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{name: "abc", data: []byte("abc"), want: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{name: "two_blocks_nist", data: []byte("abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq"), want: "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1"},
		{name: "pad_55", data: []byte(strings.Repeat("a", 55))},
		{name: "pad_56", data: []byte(strings.Repeat("a", 56))},
		{name: "pad_63", data: []byte(strings.Repeat("a", 63))},
		{name: "pad_64", data: []byte(strings.Repeat("a", 64))},
		{name: "pad_65", data: []byte(strings.Repeat("a", 65))},
		{name: "pad_119", data: []byte(strings.Repeat("b", 119))},
		{name: "pad_120", data: []byte(strings.Repeat("b", 120))},
		{name: "pad_128", data: []byte(strings.Repeat("c", 128))},
		{name: "large_1mib", data: bytes.Repeat([]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}, 1<<17)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sha256.Sum256(tc.data)
			want := stdsha256.Sum256(tc.data)
			if got != want {
				t.Fatalf("Sum256 mismatch: got %x, want %x", got, want)
			}
			if tc.want != "" && hex.EncodeToString(got[:]) != tc.want {
				t.Fatalf("Sum256 NIST mismatch: got %x, want %s", got, tc.want)
			}
		})
	}
}

func TestDigestStreamingChunkingAndRepeatedSum(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 19) // 304 bytes
	want := stdsha256.Sum256(payload)

	// Cross-block chunking via WriteBytes and repeated non-mutating Sum256.
	d := sha256.New()
	chunkSizes := []int{1, 7, 56, 64, 13, 128, 35}
	off := 0
	for _, sz := range chunkSizes {
		end := min(off+sz, len(payload))
		d.WriteBytes(payload[off:end])
		off = end
	}
	if off != len(payload) {
		d.WriteBytes(payload[off:])
	}
	first := d.Sum256()
	second := d.Sum256()
	if first != want || second != want {
		t.Fatalf("repeated Sum256 mismatch: first=%x second=%x want=%x", first, second, want)
	}

	// Continuing to write after Sum256 must match hashing the full concatenation.
	extra := []byte(strings.Repeat("Z", 73))
	d.WriteBytes(extra)
	combined := append(append([]byte(nil), payload...), extra...)
	if got, wantCombined := d.Sum256(), stdsha256.Sum256(combined); got != wantCombined {
		t.Fatalf("post-Sum256 WriteBytes mismatch: got %x, want %x", got, wantCombined)
	}

	// io.Copy multi-block streaming via Write.
	d.Reset()
	n, err := io.Copy(d, bytes.NewReader(combined))
	if err != nil || n != int64(len(combined)) {
		t.Fatalf("io.Copy = (%d, %v), want (%d, nil)", n, err, len(combined))
	}
	if got, wantCombined := d.Sum256(), stdsha256.Sum256(combined); got != wantCombined {
		t.Fatalf("io.Copy digest mismatch: got %x, want %x", got, wantCombined)
	}

	// Reset restores empty digest.
	d.Reset()
	if got, wantEmpty := d.Sum256(), stdsha256.Sum256(nil); got != wantEmpty {
		t.Fatalf("Reset digest mismatch: got %x, want %x", got, wantEmpty)
	}
}
