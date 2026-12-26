package d3d11native

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestABIOracleSnapshotMatchesStage0(t *testing.T) {
	dst := filepath.Join("testdata", "abi_oracle_snapshot.json")
	src := filepath.Join("..", "..", "cmd", "d3d11-stage0-spike", "testdata", "abi_oracle_snapshot.json")

	want, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read stage0 snapshot %s: %v", src, err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read d3d11native snapshot %s: %v", dst, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s diverged from Stage 0 %s; keep snapshots byte-identical", dst, src)
	}
}
