package modules

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeTarGz(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var buffer bytes.Buffer
	gz := gzip.NewWriter(&buffer)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		header := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDirectoryStateIsIdempotent(t *testing.T) {
	args := map[string]any{"path": filepath.Join(t.TempDir(), "sub"), "state": "directory"}
	if !runModule(t, "file", &Env{}, args).Changed {
		t.Fatal("directory should be created")
	}
	if runModule(t, "file", &Env{}, args).Changed {
		t.Fatal("existing directory should not change")
	}
}

func TestAbsentRemovesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.txt")
	mustWrite(t, path, "x")
	args := map[string]any{"path": path, "state": "absent"}
	if !runModule(t, "file", &Env{}, args).Changed {
		t.Fatal("existing file should be removed")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file should be gone")
	}
	if runModule(t, "file", &Env{}, args).Changed {
		t.Fatal("missing file should not change")
	}
}

func TestCopyWritesContentOnChange(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "motd")
	args := map[string]any{"dest": dest, "content": "hello\n"}
	if !runModule(t, "copy", &Env{}, args).Changed {
		t.Fatal("new file should be written")
	}
	if runModule(t, "copy", &Env{}, args).Changed {
		t.Fatal("same content should not change")
	}
	args["content"] = "bye\n"
	if !runModule(t, "copy", &Env{}, args).Changed {
		t.Fatal("different content should be written")
	}
	if got := readFile(t, dest); got != "bye\n" {
		t.Fatalf("unexpected content %q", got)
	}
}

func TestCopyPreservesOwnershipWhenReplacingFile(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "zabbix_agent2.conf")
	if err := os.WriteFile(dest, []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	beforeStat, ok := before.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("file does not expose unix ownership")
	}
	if !runModule(t, "copy", &Env{}, map[string]any{"dest": dest, "content": "new\n"}).Changed {
		t.Fatal("changed content should be written")
	}
	after, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	afterStat := after.Sys().(*syscall.Stat_t)
	if beforeStat.Uid != afterStat.Uid || beforeStat.Gid != afterStat.Gid {
		t.Fatalf("ownership changed from %d:%d to %d:%d", beforeStat.Uid, beforeStat.Gid, afterStat.Uid, afterStat.Gid)
	}
}
func TestLineinfileAddsReplacesAndRemoves(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts")
	mustWrite(t, path, "a\nb\n")
	env := &Env{}
	if !runModule(t, "lineinfile", env, map[string]any{"path": path, "line": "c"}).Changed {
		t.Fatal("line should be appended")
	}
	if got := readFile(t, path); got != "a\nb\nc\n" {
		t.Fatalf("unexpected content %q", got)
	}
	if runModule(t, "lineinfile", env, map[string]any{"path": path, "line": "c"}).Changed {
		t.Fatal("present line should not be added twice")
	}
	if !runModule(t, "lineinfile", env, map[string]any{"path": path, "regexp": "^b$", "line": "B"}).Changed {
		t.Fatal("matching line should be replaced")
	}
	if got := readFile(t, path); got != "a\nB\nc\n" {
		t.Fatalf("unexpected content after replace %q", got)
	}
	runModule(t, "lineinfile", env, map[string]any{"path": path, "regexp": "^a$", "state": "absent"})
	if got := readFile(t, path); got != "B\nc\n" {
		t.Fatalf("unexpected content after removal %q", got)
	}
}

func TestBlockinfileManagesMarkedBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conf")
	mustWrite(t, path, "top\n")
	args := map[string]any{"path": path, "block": "x\ny"}
	if !runModule(t, "blockinfile", &Env{}, args).Changed {
		t.Fatal("block should be inserted")
	}
	want := "top\n# BEGIN ANSIBLE MANAGED BLOCK\nx\ny\n# END ANSIBLE MANAGED BLOCK\n"
	if got := readFile(t, path); got != want {
		t.Fatalf("unexpected content %q", got)
	}
	if runModule(t, "blockinfile", &Env{}, args).Changed {
		t.Fatal("unchanged block should not be rewritten")
	}
	removal := map[string]any{"path": path, "state": "absent"}
	if !runModule(t, "blockinfile", &Env{}, removal).Changed {
		t.Fatal("block should be removed")
	}
	if got := readFile(t, path); got != "top\n" {
		t.Fatalf("unexpected content after removal %q", got)
	}
}

func TestReplaceSubstitutesPattern(t *testing.T) {
	path := filepath.Join(t.TempDir(), "words")
	mustWrite(t, path, "foo bar foo\n")
	args := map[string]any{"path": path, "regexp": "foo", "replace": "baz"}
	if !runModule(t, "replace", &Env{}, args).Changed {
		t.Fatal("matches should be replaced")
	}
	if got := readFile(t, path); got != "baz bar baz\n" {
		t.Fatalf("unexpected content %q", got)
	}
	if runModule(t, "replace", &Env{}, args).Changed {
		t.Fatal("second run without matches should not change")
	}
}

func TestStatReportsChecksum(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data")
	mustWrite(t, path, "abc")
	stat := runModule(t, "stat", &Env{}, map[string]any{"path": path}).Data["stat"].(map[string]any)
	if stat["exists"] != true || stat["size"] != int64(3) {
		t.Fatalf("unexpected stat %v", stat)
	}
	if stat["checksum"] != "a9993e364706816aba3e25717850c26c9cd0d89d" {
		t.Fatalf("unexpected checksum %v", stat["checksum"])
	}
	missing := runModule(t, "stat", &Env{}, map[string]any{"path": path + ".none"}).Data["stat"].(map[string]any)
	if missing["exists"] != false {
		t.Fatalf("missing path should report exists=false, got %v", missing)
	}
}

func TestFindMatchesPatterns(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.log"), "1")
	mustWrite(t, filepath.Join(dir, "b.txt"), "2")
	result := runModule(t, "find", &Env{}, map[string]any{"paths": dir, "patterns": "*.log"})
	if result.Data["matched"] != 1 {
		t.Fatalf("expected one match, got %v", result.Data["matched"])
	}
}

func TestUnarchiveExtractsTarGzAndHonorsCreates(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "bundle.tar.gz")
	writeTarGz(t, archive, map[string]string{"etc/app.conf": "key=value\n"})
	dest := filepath.Join(dir, "out")
	args := map[string]any{"src": archive, "dest": dest, "remote_src": true}
	if !runModule(t, "unarchive", &Env{}, args).Changed {
		t.Fatal("archive should be extracted")
	}
	if got := readFile(t, filepath.Join(dest, "etc", "app.conf")); got != "key=value\n" {
		t.Fatalf("unexpected content %q", got)
	}
	args["creates"] = filepath.Join(dest, "etc")
	if !runModule(t, "unarchive", &Env{}, args).Skipped {
		t.Fatal("existing creates path should skip extraction")
	}
}

func TestUnarchiveRejectsPathTraversal(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "evil.tar.gz")
	writeTarGz(t, archive, map[string]string{"../escape.txt": "x"})
	module, _ := Lookup("unarchive")
	args := map[string]any{"src": archive, "dest": filepath.Join(dir, "out"), "remote_src": true}
	if _, err := module.Run(&Env{}, args); err == nil {
		t.Fatal("entry outside the destination should be rejected")
	}
}
