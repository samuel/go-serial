package serial

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// sysfsFixture is a recording of the /sys and /dev files Ports reads on a machine, with the
// ports it found there. Paths start with "sys/" or "dev/".
type sysfsFixture struct {
	Comment string            `json:"comment,omitempty"`
	Files   map[string]string `json:"files"`
	Links   map[string]string `json:"links"`
	Want    []PortInfo        `json:"want"`
}

// recordFS wraps an fs.FS and records what is read through it.
type recordFS struct {
	fsys   fs.FS
	prefix string
	mu     sync.Mutex
	files  map[string]string
	links  map[string]string
}

func (r *recordFS) Open(name string) (fs.File, error) { return r.fsys.Open(name) }

func (r *recordFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return fs.ReadDir(r.fsys, name)
}

func (r *recordFS) ReadFile(name string) ([]byte, error) {
	b, err := fs.ReadFile(r.fsys, name)
	if err == nil {
		r.mu.Lock()
		r.files[r.prefix+name] = string(b)
		r.mu.Unlock()
	}
	return b, err
}

func (r *recordFS) Stat(name string) (fs.FileInfo, error) {
	fi, err := fs.Stat(r.fsys, name)
	if err == nil && fi.Mode().IsRegular() {
		// Record the file so it exists in the fixture. Some sysfs attributes can't be read;
		// their existence is what matters.
		b, _ := fs.ReadFile(r.fsys, name)
		r.mu.Lock()
		if _, ok := r.files[r.prefix+name]; !ok {
			r.files[r.prefix+name] = string(b)
		}
		r.mu.Unlock()
	}
	return fi, err
}

func (r *recordFS) ReadLink(name string) (string, error) {
	t, err := fs.ReadLink(r.fsys, name)
	if err == nil {
		r.mu.Lock()
		r.links[r.prefix+name] = t
		r.mu.Unlock()
	}
	return t, err
}

func (r *recordFS) Lstat(name string) (fs.FileInfo, error) { return fs.Lstat(r.fsys, name) }

// TestCaptureSysfs prints a fixture of this machine's serial ports when SERIAL_CAPTURE is set to
// a comment describing the machine. Run it on the machine to record, or in qemu-test:
//
//	qemu-test test -env SERIAL_CAPTURE="qemu amd64 ..." -- -run TestCaptureSysfs -v .
//
// SERIAL_CAPTURE_WAIT lists tty names, separated by spaces, to wait for first, since USB devices
// appear after boot.
func TestCaptureSysfs(t *testing.T) {
	comment := os.Getenv("SERIAL_CAPTURE")
	if comment == "" {
		t.Skip("SERIAL_CAPTURE not set")
	}
	for name := range strings.FieldsSeq(os.Getenv("SERIAL_CAPTURE_WAIT")) {
		deadline := time.Now().Add(20 * time.Second)
		for !exists(os.DirFS("/sys/class/tty"), name) {
			if time.Now().After(deadline) {
				t.Fatalf("%s didn't appear", name)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	sys, err := os.OpenRoot("/sys")
	if err != nil {
		t.Fatal(err)
	}
	dev, err := os.OpenRoot("/dev")
	if err != nil {
		t.Fatal(err)
	}
	files, links := map[string]string{}, map[string]string{}
	sysRec := &recordFS{fsys: sys.FS(), prefix: "sys/", files: files, links: links}
	devRec := &recordFS{fsys: dev.FS(), prefix: "dev/", files: files, links: links}
	ports, err := sysfsPorts(sysRec, devRec)
	if err != nil {
		t.Fatal(err)
	}
	sortPorts(ports)
	// Record the listed directories' entries, which ReadDir doesn't record, as empty files
	// when they aren't already links or files, so the listings match.
	for _, dir := range []string{"sys/class/tty", "dev/serial/by-id", "dev/serial/by-path"} {
		root, rel := sys.FS(), strings.TrimPrefix(dir, "sys/")
		if after, ok := strings.CutPrefix(dir, "dev/"); ok {
			root, rel = dev.FS(), after
		}
		entries, _ := fs.ReadDir(root, rel)
		for _, e := range entries {
			p := dir + "/" + e.Name()
			if _, ok := links[p]; !ok {
				if _, ok := files[p]; !ok {
					files[p] = ""
				}
			}
		}
	}
	out, err := json.MarshalIndent(sysfsFixture{Comment: comment, Files: files, Links: links, Want: ports}, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("--- BEGIN FIXTURE ---\n%s\n--- END FIXTURE ---\n", out)
}

func loadSysfsFixture(t *testing.T, file string) (sysFS, devFS fs.FS, want []PortInfo) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var fx sysfsFixture
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	sys, dev := fstest.MapFS{}, fstest.MapFS{}
	add := func(p string, f *fstest.MapFile) {
		switch {
		case strings.HasPrefix(p, "sys/"):
			sys[strings.TrimPrefix(p, "sys/")] = f
		case strings.HasPrefix(p, "dev/"):
			dev[strings.TrimPrefix(p, "dev/")] = f
		default:
			t.Fatalf("fixture path %q isn't under sys/ or dev/", p)
		}
	}
	for p, data := range fx.Files {
		add(p, &fstest.MapFile{Data: []byte(data), Mode: 0o444})
	}
	for p, target := range fx.Links {
		add(p, &fstest.MapFile{Data: []byte(target), Mode: fs.ModeSymlink | 0o777})
	}
	return sys, dev, fx.Want
}

func TestSysfsFixtures(t *testing.T) {
	files, err := filepath.Glob("testdata/sysfs/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no fixtures")
	}
	for _, file := range files {
		t.Run(strings.TrimSuffix(path.Base(file), ".json"), func(t *testing.T) {
			sysFS, devFS, want := loadSysfsFixture(t, file)
			got, err := sysfsPorts(sysFS, devFS)
			if err != nil {
				t.Fatal(err)
			}
			sortPorts(got)
			if !reflect.DeepEqual(got, want) {
				g, _ := json.MarshalIndent(got, "", "  ")
				w, _ := json.MarshalIndent(want, "", "  ")
				t.Fatalf("got\n%s\nwant\n%s", g, w)
			}
		})
	}
}
