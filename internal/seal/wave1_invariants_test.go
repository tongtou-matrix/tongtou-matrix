package seal

import "testing"

func TestWaveMut04(t *testing.T) {
	if _, _, err := SealBytes([]byte("a\nb"), "x.md"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SealBytes([]byte("a\r\nb"), "x.md"); err == nil {
		t.Fatal("MUT-04 carriage return in body")
	}
}

func TestWaveMut05(t *testing.T) {
	if _, _, err := SealBytes([]byte("x path=y"), "x.md"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SealBytes([]byte("path=y"), "x.md"); err == nil {
		t.Fatal("MUT-05 embedded footer anchor")
	}
}
