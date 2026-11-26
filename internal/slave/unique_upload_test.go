package slave

import (
	"io"
	"testing"
)

func TestUniqueUploadBodyUniqueAndSized(t *testing.T) {
	const size = 4096
	a := newUniqueUploadBody(size, "task/slave/0/a")
	b := newUniqueUploadBody(size, "task/slave/0/b")
	ab, err := io.ReadAll(a)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := io.ReadAll(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(ab) != size || len(bb) != size {
		t.Fatalf("lengths %d/%d, want %d", len(ab), len(bb), size)
	}
	if string(ab[:32]) == string(bb[:32]) {
		t.Fatal("different seeds produced identical unique prefix")
	}
}
