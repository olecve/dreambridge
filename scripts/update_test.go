// Package scripts holds the tests of the update scripts that the release
// packages carry (update.sh on macOS, update.ps1 on Windows). They run each
// script against a fake GitHub on localhost, so nothing is downloaded.
package scripts

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const platform = "test-platform"

// exeName is dreambridge's file name on this OS.
func exeName() string {
	if runtime.GOOS == "windows" {
		return "dreambridge.exe"
	}
	return "dreambridge"
}

// buildFake builds a stand-in dreambridge that prints version for -version.
func buildFake(t *testing.T, version string) []byte {
	t.Helper()
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "go.mod"), []byte("module fake\n\ngo 1.21\n"), 0o644)
	os.WriteFile(filepath.Join(src, "main.go"), []byte(`package main

import ("fmt"; "os"; "time")

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "-version" {
		fmt.Println("dreambridge", version)
	}
	if len(os.Args) > 1 && os.Args[1] == "-serve" {
		fmt.Println("serving")
		time.Sleep(time.Minute)
	}
}
`), 0o644)
	out := filepath.Join(src, exeName())
	cmd := exec.Command("go", "build", "-ldflags", "-X main.version="+version, "-o", out, ".")
	cmd.Dir = src
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the fake dreambridge: %v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// packageZip builds a release zip like package.sh does: one folder named
// after the package, with the program and sdcpp/.
func packageZip(t *testing.T, name string, exe []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(path string, data []byte, mode os.FileMode) {
		h := &zip.FileHeader{Name: name + "/" + path, Method: zip.Deflate}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(data)
	}
	add(exeName(), exe, 0o755)
	add("sdcpp/sd-server", []byte("new sd-server"), 0o755)
	add("README.txt", []byte("new readme"), 0o644)
	zw.Close()
	return buf.Bytes()
}

// fakeGitHub serves a release list with one release, tag, holding zip and
// a SHA256SUMS that lists sum for it.
func fakeGitHub(t *testing.T, tag string, zipData []byte, sum string) string {
	t.Helper()
	name := "dreambridge-" + tag + "-" + platform + ".zip"
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {
		dl := srv.URL + "/download/" + tag + "/"
		json.NewEncoder(w).Encode([]map[string]any{{
			"tag_name": tag, "prerelease": true,
			"assets": []map[string]any{
				{"name": "dreambridge-" + tag + "-other-platform.zip", "size": 1, "browser_download_url": dl + "dreambridge-" + tag + "-other-platform.zip"},
				{"name": name, "size": len(zipData), "browser_download_url": dl + name},
				{"name": "SHA256SUMS", "size": 100, "browser_download_url": dl + "SHA256SUMS"},
			},
		}})
	})
	mux.HandleFunc("/download/"+tag+"/"+name, func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(zipData))
	})
	mux.HandleFunc("/download/"+tag+"/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  dreambridge-%s-other-platform.zip\n%s  %s\n", strings.Repeat("0", 64), tag, sum, name)
	})
	return srv.URL + "/releases"
}

// install lays out an installed package folder with the update script.
func install(t *testing.T, exe []byte) string {
	t.Helper()
	// Brackets and spaces: PowerShell takes [ ] in paths as wildcards.
	dir := filepath.Join(t.TempDir(), "my [AI] tools")
	write := func(path, data string, mode os.FileMode) {
		p := filepath.Join(dir, path)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(exeName(), string(exe), 0o755)
	write("sdcpp/sd-server", "old sd-server", 0o755)
	write("README.txt", "old readme", 0o644)
	write("models/my-model.gguf", "my model", 0o644)
	write("logs/dreambridge.log", "my log", 0o644)
	write("settings.json", `{"mode":"safe"}`, 0o600)
	for _, s := range []string{"update.sh", "update.ps1", "update.bat"} {
		b, err := os.ReadFile(s)
		if err != nil {
			t.Fatal(err)
		}
		write(s, string(b), 0o755)
	}
	return dir
}

// runUpdate runs this OS's update script in dir, without asking.
func runUpdate(t *testing.T, dir, api string) (string, error) {
	t.Helper()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(dir, "update.ps1"), "-Yes")
	} else {
		if _, err := exec.LookPath("unzip"); err != nil {
			t.Skip("no unzip")
		}
		cmd = exec.Command("sh", filepath.Join(dir, "update.sh"), "-y")
	}
	cmd.Env = append(os.Environ(), "DREAMBRIDGE_UPDATE_API="+api, "DREAMBRIDGE_UPDATE_PLATFORM="+platform)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// version runs the installed dreambridge with -version.
func version(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command(filepath.Join(dir, exeName()), "-version").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestUpdateInstallsTheNewestReleaseAndKeepsUserFiles(t *testing.T) {
	zipData := packageZip(t, "dreambridge-v0.0.2-"+platform, buildFake(t, "v0.0.2"))
	sum := sha256.Sum256(zipData)
	api := fakeGitHub(t, "v0.0.2", zipData, hex.EncodeToString(sum[:]))
	dir := install(t, buildFake(t, "v0.0.1"))

	out, err := runUpdate(t, dir, api)
	if err != nil {
		t.Fatalf("update failed: %v\n%s", err, out)
	}
	if v := version(t, dir); v != "dreambridge v0.0.2" {
		t.Fatalf("installed %q after the update\n%s", v, out)
	}
	for path, want := range map[string]string{
		"sdcpp/sd-server":                  "new sd-server",
		"README.txt":                       "new readme",
		"models/my-model.gguf":             "my model",
		"logs/dreambridge.log":             "my log",
		"settings.json":                    `{"mode":"safe"}`,
		".update/previous/sdcpp/sd-server": "old sd-server",
		".update/previous/README.txt":      "old readme",
	} {
		if got := read(t, filepath.Join(dir, path)); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".update", "new")); !os.IsNotExist(err) {
		t.Error("the unpacked download was left behind")
	}

	out, err = runUpdate(t, dir, api)
	if err != nil || !strings.Contains(out, "Already up to date") {
		t.Fatalf("a second run should find nothing newer: %v\n%s", err, out)
	}
}

func TestUpdateRefusesADownloadThatDoesNotMatchItsSum(t *testing.T) {
	zipData := packageZip(t, "dreambridge-v0.0.2-"+platform, buildFake(t, "v0.0.2"))
	api := fakeGitHub(t, "v0.0.2", zipData, strings.Repeat("ab", 32))
	dir := install(t, buildFake(t, "v0.0.1"))

	out, err := runUpdate(t, dir, api)
	if err == nil || !strings.Contains(out, "does not match SHA256SUMS") {
		t.Fatalf("a bad download should stop the update: %v\n%s", err, out)
	}
	if v := version(t, dir); v != "dreambridge v0.0.1" {
		t.Fatalf("a refused update changed the program: %q", v)
	}
	if got := read(t, filepath.Join(dir, "sdcpp", "sd-server")); got != "old sd-server" {
		t.Fatalf("a refused update changed sdcpp: %q", got)
	}
}

func TestUpdateRefusesWhileDreambridgeRuns(t *testing.T) {
	zipData := packageZip(t, "dreambridge-v0.0.2-"+platform, buildFake(t, "v0.0.2"))
	sum := sha256.Sum256(zipData)
	api := fakeGitHub(t, "v0.0.2", zipData, hex.EncodeToString(sum[:]))
	dir := install(t, buildFake(t, "v0.0.1"))

	// Started by a relative path, as "./dreambridge" in the README.
	srv := exec.Command("."+string(filepath.Separator)+exeName(), "-serve")
	srv.Dir = dir
	stdout, _ := srv.StdoutPipe()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Process.Kill(); srv.Wait() })
	if _, err := stdout.Read(make([]byte, 8)); err != nil { // "serving": it runs
		t.Fatal(err)
	}

	out, err := runUpdate(t, dir, api)
	if err == nil || !strings.Contains(out, "is running from this folder") {
		t.Fatalf("an update while dreambridge runs should stop: %v\n%s", err, out)
	}
	srv.Process.Kill()
	srv.Wait()
	if v := version(t, dir); v != "dreambridge v0.0.1" {
		t.Fatalf("the refused update changed the program: %q", v)
	}
}

func TestAFailedUpdatePutsThePreviousVersionBack(t *testing.T) {
	zipData := packageZip(t, "dreambridge-v0.0.2-"+platform, buildFake(t, "v0.0.2"))
	sum := sha256.Sum256(zipData)
	api := fakeGitHub(t, "v0.0.2", zipData, hex.EncodeToString(sum[:]))
	dir := install(t, buildFake(t, "v0.0.1"))
	os.MkdirAll(filepath.Join(dir, ".update", "previous"), 0o755)
	os.WriteFile(filepath.Join(dir, ".update", "previous", "README.txt"), []byte("last good backup"), 0o644)

	// sdcpp cannot be moved, after dreambridge and README.txt were: on
	// Windows a file in it is held open, elsewhere the folder is read-only
	// (moving a folder updates its ".." entry, which needs write access).
	sdcpp := filepath.Join(dir, "sdcpp")
	if runtime.GOOS == "windows" {
		f, err := os.Open(filepath.Join(sdcpp, "sd-server"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
	} else {
		os.Chmod(sdcpp, 0o555)
		t.Cleanup(func() { os.Chmod(sdcpp, 0o755) })
	}

	out, err := runUpdate(t, dir, api)
	if err == nil || !strings.Contains(out, "could not replace sdcpp") || !strings.Contains(out, "put back") {
		t.Fatalf("a failed move should stop and put the files back: %v\n%s", err, out)
	}
	if v := version(t, dir); v != "dreambridge v0.0.1" {
		t.Fatalf("after a failed update the program is %q, want the previous one", v)
	}
	for path, want := range map[string]string{
		"README.txt":                  "old readme",
		"sdcpp/sd-server":             "old sd-server",
		".update/previous/README.txt": "last good backup",
	} {
		if got := read(t, filepath.Join(dir, path)); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
}

func TestOneUpdateAtATime(t *testing.T) {
	zipData := packageZip(t, "dreambridge-v0.0.2-"+platform, buildFake(t, "v0.0.2"))
	sum := sha256.Sum256(zipData)
	api := fakeGitHub(t, "v0.0.2", zipData, hex.EncodeToString(sum[:]))
	dir := install(t, buildFake(t, "v0.0.1"))
	work := filepath.Join(dir, ".update")
	os.MkdirAll(work, 0o755)

	// Another update holds the lock: on Windows an open lock file, elsewhere
	// a lock folder with a live process's PID (this test's).
	release := func() {}
	if runtime.GOOS == "windows" {
		f, err := os.Create(filepath.Join(work, "lock"))
		if err != nil {
			t.Fatal(err)
		}
		release = func() { f.Close() }
	} else {
		os.MkdirAll(filepath.Join(work, "lock"), 0o755)
		os.WriteFile(filepath.Join(work, "lock", "pid"), []byte(fmt.Sprint(os.Getpid())), 0o644)
		release = func() { // as if that update was killed: its PID is gone
			os.WriteFile(filepath.Join(work, "lock", "pid"), []byte("999999999"), 0o644)
		}
	}
	out, err := runUpdate(t, dir, api)
	if err == nil || !strings.Contains(out, "another update of this folder is running") {
		t.Fatalf("a second update should wait for the first: %v\n%s", err, out)
	}
	if v := version(t, dir); v != "dreambridge v0.0.1" {
		t.Fatalf("the refused update changed the program: %q", v)
	}

	release()
	if out, err := runUpdate(t, dir, api); err != nil {
		t.Fatalf("with the lock released, the update should run: %v\n%s", err, out)
	}
	if v := version(t, dir); v != "dreambridge v0.0.2" {
		t.Fatalf("installed %q", v)
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(filepath.Join(work, "lock")); !os.IsNotExist(err) {
			t.Fatal("the update left its lock behind")
		}
	}
}

// TestBatchFilesHaveWindowsLineEnds guards .gitattributes: with LF line ends
// alone, cmd can miss a goto label.
func TestBatchFilesHaveWindowsLineEnds(t *testing.T) {
	b, err := os.ReadFile("update.bat")
	if err != nil {
		t.Fatal(err)
	}
	if lf, crlf := bytes.Count(b, []byte("\n")), bytes.Count(b, []byte("\r\n")); lf == 0 || lf != crlf {
		t.Fatalf("update.bat has %d line ends, %d of them CRLF: check out with .gitattributes' eol=crlf", lf, crlf)
	}
}
