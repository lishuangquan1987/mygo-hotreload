package main

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lishuangquan1987/mygo-hotreload/hostlib"
)

// hostPkgDefault is where the preview host lives; a project's go.mod gets a
// replace pointing at the vendored copy.
const hostPkgDefault = "github.com/lishuangquan1987/mygo-hotreload/hostlib"

// mygoGen names the two mygo UI API generations the host can drive.
type mygoGen string

const (
	genV0 mygoGen = "v0" // views take *ui.Context, int-sized Tester, Move/Key
	genV1 mygoGen = "v1" // views take nothing, float Tester, MoveTo/KeyPress
)

// vendorHostlib writes a self-contained copy of the preview host beside the
// generated entry, with the driver matching the project's mygo generation,
// and wires it into the generated modfile.
func vendorHostlib(root, modfile, dst, hostPkg string) (mygoGen, string, error) {
	stamp := cachedHostlibStamp(hostPkg)
	dir, version := cachedMygoModule(root, modfile)
	gen := cachedGeneration(dir, version)
	// Re-vendoring costs seven file writes on every rebuild. Keep an existing
	// copy only when its hostlib stamp AND the project's currently resolved
	// mygo generation/version agree: go.mod (or a local replace's checked-out
	// generation) can change while this tool is running, and a cached v1
	// driver would otherwise be reused forever.
	if oldGen, oldVersion, ok := readVendorStamp(dst, stamp); ok {
		sameVersion := version == oldVersion || (version == "" && oldVersion == "")
		sameGen := gen == oldGen || (gen == "" && sameVersion)
		if sameVersion && sameGen {
			if err := wireModfile(modfile, hostPkg, dst, root); err != nil {
				return oldGen, oldVersion, err
			}
			return oldGen, oldVersion, nil
		}
	}
	if gen == "" {
		return "", "", fmt.Errorf("cannot tell which mygo generation %s uses (looked for ui.NewTester signature)", dir)
	}

	if err := os.MkdirAll(dst, 0o755); err != nil {
		return gen, "", err
	}
	src := hostlib.Sources()
	entries, err := fs.ReadDir(src, ".")
	if err != nil {
		return gen, "", err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		// driver.go is the v1 driver; it is replaced wholesale for v0 projects.
		if gen == genV0 && name == "driver.go" {
			continue
		}
		data, err := fs.ReadFile(src, name)
		if err != nil {
			return gen, "", err
		}
		if gen == genV0 && name == "driver_v0.go" {
			data = stripBuildTag(data)
			name = "driver.go"
		}
		if gen == genV1 && name == "driver_v0.go" {
			continue // built only when selected
		}
		if err := os.WriteFile(filepath.Join(dst, name), data, 0o644); err != nil {
			return gen, "", err
		}
	}

	require := ""
	if version != "" {
		require = "\nrequire github.com/egoist/mygo " + version + "\n"
	}
	gomod := fmt.Sprintf("module %s\n\ngo 1.27\n%s", hostPkg, require)
	if err := os.WriteFile(filepath.Join(dst, "go.mod"), []byte(gomod), 0o644); err != nil {
		return gen, "", err
	}
	if err := wireModfile(modfile, hostPkg, dst, root); err != nil {
		return gen, "", err
	}
	if err := os.WriteFile(filepath.Join(dst, "hostlib.stamp"), []byte(stamp+"\n"+string(gen)+"\n"+version+"\n"), 0o644); err != nil {
		return gen, version, err
	}
	return gen, version, nil
}

// hostlibStamp identifies the hostlib sources this binary carries, so a
// vendored copy from an older build is replaced and a current one is kept.
func hostlibStamp(hostPkg string) string {
	h := sha1.New()
	entries, err := fs.ReadDir(hostlib.Sources(), ".")
	if err != nil {
		return hostPkg
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		b, err := fs.ReadFile(hostlib.Sources(), e.Name())
		if err != nil {
			continue
		}
		h.Write([]byte(e.Name()))
		h.Write(b)
	}
	h.Write([]byte(hostPkg))
	return hex.EncodeToString(h.Sum(nil))
}

// readVendorStamp accepts an existing vendored copy only when it was written
// by this exact hostlib.
func readVendorStamp(dst, stamp string) (mygoGen, string, bool) {
	b, err := os.ReadFile(filepath.Join(dst, "hostlib.stamp"))
	if err != nil {
		return "", "", false
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 || lines[0] != stamp {
		return "", "", false
	}
	if _, err := os.Stat(filepath.Join(dst, "host.go")); err != nil {
		return "", "", false
	}
	return mygoGen(lines[1]), lines[2], true
}

// stripBuildTag drops a leading //go:build line (and the blank line after it)
// so the v0 driver compiles unconditionally in the vendored copy.
func stripBuildTag(src []byte) []byte {
	text := string(src)
	if strings.HasPrefix(text, "//go:build") {
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
			text = strings.TrimPrefix(text, "\n")
		}
	}
	return []byte(text)
}

// mygoModule locates the mygo source dir and version for a project, honouring
// the project's own replace directives.
func mygoModule(root, modfile string) (dir, version string) {
	out, err := goCmd(root, "list", "-modfile="+modfile, "-m", "-f", "{{.Dir}}|{{.Version}}", "github.com/egoist/mygo")
	if err == nil {
		parts := strings.SplitN(strings.TrimSpace(out), "|", 2)
		if len(parts) == 2 {
			return parts[0], parts[1]
		}
	}
	// Fall back to the require line in the modfile.
	if b, err := os.ReadFile(modfile); err == nil {
		re := regexp.MustCompile(`github\.com/egoist/mygo\s+(v[0-9][^\s]*)`)
		if m := re.FindStringSubmatch(string(b)); m != nil {
			return "", m[1]
		}
	}
	return "", ""
}

// mygoGeneration sniffs the ui.NewTester signature: mygo v0.x passes the view
// a *ui.Context and int sizes, v1.x passes nothing and float32 sizes.
func mygoGeneration(dir string) mygoGen {
	if dir == "" {
		return ""
	}
	uiDir := filepath.Join(dir, "ui")
	entries, err := os.ReadDir(uiDir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(uiDir, e.Name()))
		if err != nil {
			continue
		}
		text := string(b)
		switch {
		case strings.Contains(text, "func NewTester(view func(c *Context)"):
			return genV0
		case strings.Contains(text, "func NewTester(view func()"):
			return genV1
		}
	}
	return ""
}

// hostlibStamps caches the embedded sources' stamp per host package: the
// sources cannot change while this binary runs, so hashing them on every
// round bought nothing.
var hostlibStamps = struct {
	mu    sync.Mutex
	byPkg map[string]string
}{byPkg: map[string]string{}}

func cachedHostlibStamp(hostPkg string) string {
	hostlibStamps.mu.Lock()
	defer hostlibStamps.mu.Unlock()
	if s, ok := hostlibStamps.byPkg[hostPkg]; ok {
		return s
	}
	s := hostlibStamp(hostPkg)
	hostlibStamps.byPkg[hostPkg] = s
	return s
}

// moduleLookups caches `go list -m` between rounds: the answer only changes
// when a module file does, while the command loads the whole module graph
// (a second or more on a large project).
var moduleLookups = struct {
	mu    sync.Mutex
	byKey map[string][2]string
}{byKey: map[string][2]string{}}

func cachedMygoModule(root, modfile string) (dir, version string) {
	h := sha1.New()
	for _, p := range []string{modfile, filepath.Join(root, "go.mod"), filepath.Join(root, "go.sum"), filepath.Join(root, "go.work")} {
		b, _ := os.ReadFile(p)
		h.Write([]byte(p))
		h.Write(b)
	}
	key := root + "\x00" + modfile + "\x00" + hex.EncodeToString(h.Sum(nil))
	moduleLookups.mu.Lock()
	if v, ok := moduleLookups.byKey[key]; ok {
		moduleLookups.mu.Unlock()
		return v[0], v[1]
	}
	moduleLookups.mu.Unlock()
	dir, version = mygoModule(root, modfile)
	moduleLookups.mu.Lock()
	moduleLookups.byKey[key] = [2]string{dir, version}
	moduleLookups.mu.Unlock()
	return dir, version
}

// generations caches the generation sniff keyed by the mygo checkout, its
// version and the newest file time in its ui directory: a local replace's
// signature change is still noticed, without reading the sources per round.
var generations = struct {
	mu    sync.Mutex
	byKey map[string]mygoGen
}{byKey: map[string]mygoGen{}}

func cachedGeneration(dir, version string) mygoGen {
	if dir == "" {
		return ""
	}
	entries, err := os.ReadDir(filepath.Join(dir, "ui"))
	if err != nil {
		return mygoGeneration(dir)
	}
	var newest time.Time
	for _, e := range entries {
		if info, ierr := e.Info(); ierr == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	key := dir + "\x00" + version + "\x00" + strconv.FormatInt(newest.UnixNano(), 10)
	generations.mu.Lock()
	if gen, ok := generations.byKey[key]; ok {
		generations.mu.Unlock()
		return gen
	}
	generations.mu.Unlock()
	gen := mygoGeneration(dir)
	generations.mu.Lock()
	generations.byKey[key] = gen
	generations.mu.Unlock()
	return gen
}

// wireModfile makes the generated modfile require and replace the vendored
// host, without touching the project's own go.mod.
func wireModfile(modfile, hostPkg, dst, root string) error {
	b, err := os.ReadFile(modfile)
	if err != nil {
		return err
	}
	text := string(b)
	rel, err := filepath.Rel(root, dst)
	if err != nil {
		rel = dst
	}
	rel = "./" + filepath.ToSlash(rel)

	if !strings.Contains(text, "require "+hostPkg) {
		text += "\nrequire " + hostPkg + " v0.0.0\n"
	}
	replaceLine := "replace " + hostPkg + " => " + rel
	if !strings.Contains(text, replaceLine) {
		// Drop a stale replace (e.g. a different checkout) before adding ours.
		re := regexp.MustCompile(`(?m)^replace\s+` + regexp.QuoteMeta(hostPkg) + `\s+=>.*$`)
		text = re.ReplaceAllString(text, "")
		text += "\n" + replaceLine + "\n"
	}
	return writeFileIfChanged(modfile, []byte(text))
}

// goCmdBash runs the same command through a POSIX shell, when one is
// installed. On Windows the toolchain sometimes cannot be spawned from a
// long-lived GUI-less process (a bare "exit status 5", no output); a shell
// started fresh gets through. Last resort only.
func goCmdBash(dir string, args ...string) (string, error) {
	sh, err := exec.LookPath("bash")
	if err != nil {
		return "", err
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	cmd := exec.Command(sh, "-c", "go "+strings.Join(quoted, " "))
	cmd.Dir = dir
	configureChildProcess(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// goCmdShell runs the same command through cmd.exe. Windows occasionally
// fails a direct spawn of the go toolchain inside a long-lived process
// (a bare "exit status 5" with nothing on either stream, while the identical
// command works from a shell); going through cmd.exe sidesteps it.
func goCmdShell(dir string, args ...string) (string, error) {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
	}
	cmd := exec.Command("cmd", "/c", "go "+strings.Join(quoted, " "))
	cmd.Dir = dir
	configureChildProcess(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// goCmd runs a go subcommand in dir and returns combined output.
//
// The toolchain gets its own console-less process group: a long-lived parent
// that has spawned and killed console children can otherwise fail to start
// another console program with a bare "exit status 5".
func goCmd(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	configureChildProcess(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		// Windows sometimes reports a bare exit status with nothing on either
		// stream; keep the command line so the failure is diagnosable.
		return fmt.Sprintf("go %s (in %s): %v", strings.Join(args, " "), dir, err), err
	}
	return string(out), err
}
