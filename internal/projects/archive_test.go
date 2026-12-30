package projects

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractZipAndFindRoot(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "pkg.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("pkg/wb_upgrade.py")
	w.Write([]byte("print('ok')\n"))
	w2, _ := zw.Create("pkg/bin/tool")
	w2.Write([]byte("bin"))
	zw.Close()
	f.Close()

	dest := filepath.Join(dir, "out")
	if err := extractZip(zipPath, dest); err != nil {
		t.Fatal(err)
	}
	root, err := findAppRoot(dest, "wb_upgrade.py")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(root) != "pkg" {
		t.Fatalf("根目录识别错误: %s", root)
	}
	if _, err := os.Stat(filepath.Join(root, "bin", "tool")); err != nil {
		t.Fatal(err)
	}
}

func TestExtractZipRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "bad.zip")
	f, _ := os.Create(zipPath)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("../evil.txt")
	w.Write([]byte("x"))
	zw.Close()
	f.Close()
	if err := extractZip(zipPath, filepath.Join(dir, "out")); err == nil {
		t.Fatal("应当拒绝越界路径")
	}
}

func TestExtractTarGzSymlink(t *testing.T) {
	dir := t.TempDir()
	tarPath := filepath.Join(dir, "pkg.tar.gz")
	f, _ := os.Create(tarPath)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "serve.py", Mode: 0o755, Size: 3, Typeflag: tar.TypeReg})
	tw.Write([]byte("abc"))
	tw.WriteHeader(&tar.Header{Name: "link.py", Linkname: "serve.py", Typeflag: tar.TypeSymlink})
	tw.Close()
	gz.Close()
	f.Close()

	dest := filepath.Join(dir, "out")
	if err := extractTarGz(tarPath, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "link.py")); err != nil {
		t.Fatal(err)
	}
	root, err := findAppRoot(dest, "serve.py")
	if err != nil || root != dest {
		t.Fatalf("根目录识别错误: %s %v", root, err)
	}
}
