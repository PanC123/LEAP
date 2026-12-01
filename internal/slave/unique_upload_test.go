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

func TestUniqueUploadBodyMatchesBytePattern(t *testing.T) {
	const size = 1000
	body := newUniqueUploadBody(size, "pattern-seed")
	var got []byte
	buf := make([]byte, 77)
	for {
		n, err := body.Read(buf)
		got = append(got, buf[:n]...)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != size {
		t.Fatalf("len=%d, want %d", len(got), size)
	}
	for i, b := range got {
		var want byte
		if i < len(body.header) {
			want = body.header[i]
		} else {
			want = body.fill ^ byte(i)
		}
		if b != want {
			t.Fatalf("byte %d = %#x, want %#x", i, b, want)
		}
	}
}

func BenchmarkUniqueUploadBody(b *testing.B) {
	const size = 64 << 20
	b.SetBytes(size)
	for i := 0; i < b.N; i++ {
		body := newUniqueUploadBody(size, "benchmark-seed")
		if _, err := io.Copy(io.Discard, body); err != nil {
			b.Fatal(err)
		}
	}
}

func TestAppendUniquePathSuffix(t *testing.T) {
	cases := []struct {
		in, suffix, want string
	}{
		{"http://h/artifactory/bench/t/s/1.data", "abc", "http://h/artifactory/bench/t/s/1-abc.data"},
		{"http://h/a/1.data?x=1", "abc", "http://h/a/1-abc.data?x=1"},
		{"http://h/a/file", "abc", "http://h/a/file-abc"},
	}
	for _, c := range cases {
		got, err := appendUniquePathSuffix(c.in, c.suffix)
		if err != nil {
			t.Fatalf("appendUniquePathSuffix(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("appendUniquePathSuffix(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
