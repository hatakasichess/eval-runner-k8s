// Package payload carries folders into a pod: as a compressed archive, cut into parts that fit into ConfigMaps.
//
// A ConfigMap could also be mounted as it is. But then every file is a symbolic link, no name may contain a
// slash, and the size ends at 1 MiB. Some graders need more than that.
package payload

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
)

const (
	// PartSize is below the limit of a ConfigMap, 1 MiB for everything in it.
	PartSize = 900 << 10
	// MaxSize is the most that one archive may have after compression. It all goes through etcd.
	MaxSize = 8 << 20
	// maxUnpacked protects the disk of the node from an archive that is small only when compressed.
	maxUnpacked = 256 << 20
)

// Pack puts folders into one archive. The keys are the names that the folders get in it.
// The same files always give the same bytes.
func Pack(folders map[string]string) ([]byte, error) {
	var buffer bytes.Buffer
	zipped := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(zipped)

	names := make([]string, 0, len(folders))
	for name := range folders {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := addFolder(archive, name, folders[name]); err != nil {
			return nil, err
		}
	}
	if err := errors.Join(archive.Close(), zipped.Close()); err != nil {
		return nil, err
	}
	if buffer.Len() > MaxSize {
		return nil, fmt.Errorf("the files have %d bytes after compression, the limit is %d: put them into the image", buffer.Len(), MaxSize)
	}
	return buffer.Bytes(), nil
}

func addFolder(archive *tar.Writer, name, folder string) error {
	// WalkDir goes in lexical order, so the archive does not depend on the file system.
	return filepath.WalkDir(folder, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(folder, file)
		if err != nil {
			return err
		}
		target := path.Join(name, filepath.ToSlash(relative))
		if entry.IsDir() {
			return archive.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: target + "/", Mode: 0o755})
		}
		// A link in a solution could point at a file of this computer.
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", file)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if err := archive.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: target, Mode: 0o644, Size: int64(len(data))}); err != nil {
			return err
		}
		_, err = archive.Write(data)
		return err
	})
}

// Split cuts an archive into parts of at most PartSize bytes.
func Split(data []byte) [][]byte {
	var parts [][]byte
	for len(data) > PartSize {
		parts = append(parts, data[:PartSize])
		data = data[PartSize:]
	}
	return append(parts, data)
}

// Unpack writes an archive into a folder. Every file is readable for all: the pod does not run as root.
func Unpack(source io.Reader, folder string) error {
	zipped, err := gzip.NewReader(source)
	if err != nil {
		return err
	}
	archive := tar.NewReader(zipped)
	left := int64(maxUnpacked)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if !filepath.IsLocal(header.Name) {
			return fmt.Errorf("%q leaves the folder", header.Name)
		}
		target := filepath.Join(folder, header.Name)
		switch header.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0o755)
		case tar.TypeReg:
			if left -= header.Size; left < 0 {
				return fmt.Errorf("the files have more than %d bytes", maxUnpacked)
			}
			err = writeFile(target, archive)
		default:
			err = fmt.Errorf("%q is not a regular file", header.Name)
		}
		if err != nil {
			return err
		}
	}
}

func writeFile(target string, source io.Reader) error {
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, source)
	return errors.Join(err, file.Close())
}
