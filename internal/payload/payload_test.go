package payload

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRoundTrip(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	write(t, filepath.Join(source, "work", "src", "a.py"), "print(1)\n")
	write(t, filepath.Join(source, "judge", "cases.json"), "[]")
	folders := map[string]string{"m0": filepath.Join(source, "work"), "m1": filepath.Join(source, "judge")}

	data, err := Pack(folders)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := Pack(folders)
	if !bytes.Equal(data, again) {
		t.Error("the same files gave different archives")
	}
	if err := Unpack(bytes.NewReader(data), target); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"m0/src/a.py": "print(1)\n", "m1/cases.json": "[]"} {
		got, err := os.ReadFile(filepath.Join(target, name))
		if err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestSplit(t *testing.T) {
	for _, size := range []int{0, 1, PartSize, PartSize + 1, 3*PartSize - 1} {
		data := make([]byte, size)
		rand.New(rand.NewSource(1)).Read(data)
		parts := Split(data)
		for i, part := range parts {
			if len(part) > PartSize {
				t.Errorf("%d bytes: part %d has %d", size, i, len(part))
			}
		}
		if !bytes.Equal(bytes.Join(parts, nil), data) {
			t.Errorf("%d bytes: the parts do not add up", size)
		}
	}
}

func TestPackRefusesLinks(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "secret"), "x")
	solution := filepath.Join(dir, "solution")
	write(t, filepath.Join(solution, "a"), "x")
	if err := os.Symlink(filepath.Join(dir, "secret"), filepath.Join(solution, "link")); err != nil {
		t.Skip("this computer cannot make symbolic links")
	}
	if _, err := Pack(map[string]string{"m0": solution}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("got %v", err)
	}
}

func TestPackRefusesTooMuch(t *testing.T) {
	dir := t.TempDir()
	data := make([]byte, MaxSize+1)
	rand.New(rand.NewSource(1)).Read(data)
	write(t, filepath.Join(dir, "big"), string(data))
	if _, err := Pack(map[string]string{"m0": dir}); err == nil || !strings.Contains(err.Error(), "the limit is") {
		t.Errorf("got %v", err)
	}
}

func TestUnpackRefuses(t *testing.T) {
	for name, header := range map[string]tar.Header{
		"parent folder": {Typeflag: tar.TypeReg, Name: "../a"},
		"absolute path": {Typeflag: tar.TypeReg, Name: "/a"},
		"link":          {Typeflag: tar.TypeSymlink, Name: "a", Linkname: "/etc/passwd"},
		"too big":       {Typeflag: tar.TypeReg, Name: "a", Size: maxUnpacked + 1},
	} {
		t.Run(name, func(t *testing.T) {
			var buffer bytes.Buffer
			zipped := gzip.NewWriter(&buffer)
			archive := tar.NewWriter(zipped)
			if err := archive.WriteHeader(&header); err != nil {
				t.Fatal(err)
			}
			_ = archive.Flush()
			_ = zipped.Close()
			if err := Unpack(&buffer, t.TempDir()); err == nil {
				t.Error("no error")
			}
		})
	}
}
