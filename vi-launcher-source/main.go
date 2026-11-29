// vi-launcher: manage VIctory / Neptune forks and launch the game with any of them.
//
// It runs a small web page on 127.0.0.1 (only this computer can reach it) and opens it in the
// default browser. Every request to the page's API carries a random token from the address,
// so other websites can't send it commands.
//
// Building and running VIctory needs Windows (it uses Direct3D 12). On macOS the launcher can
// download and update forks, but not build or run them.
package main

import (
	"bufio"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const appName = "vi-launcher"
const version = "1.1.1"

//go:embed ui.html
var uiFiles embed.FS

// ---------- configuration ----------

type Fork struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	URL           string `json:"url"`
	Branch        string `json:"branch"`
	Folder        string `json:"folder"`
	Local         bool   `json:"local"`
	LaunchArgs    string `json:"launchArgs"`
	ArgsSet       bool   `json:"argsSet"`
	Env           string `json:"env"`
	SeparateCache bool   `json:"separateCache"`
}

type Config struct {
	GamePath string  `json:"gamePath"`
	Console  string  `json:"console"`
	Forks    []*Fork `json:"forks"`
}

type Preset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Branch string `json:"branch"`
}

// Forks named in Neptune's own documentation. Listed for convenience, not vetted by this tool.
var presets = []Preset{
	{"Neptune (zm0kiemedia)", "https://github.com/zm0kiemedia/Neptune_VI", ""},
	{"VIctory (Marvisak, original)", "https://github.com/Marvisak/VIctory", ""},
	{"victory-fork (fxceless)", "https://github.com/fxceless/victory-fork", ""},
	{"victory-amd (myokex)", "https://github.com/myokex/victory-amd", ""},
	{"victory-amd (JoshuaO22)", "https://github.com/JoshuaO22/victory-amd", "victory-amd"},
}

// Launcher scripts looked for in a fork, first found wins.
var scriptCandidates = []string{
	`target\release\play-max.ps1`, `target\release\play-zm.ps1`, `tools\play-zm.ps1`, `tools\play.ps1`, `play.ps1`,
}

var (
	dataDir  string
	cfgPath  string
	reposDir string
	cacheDir string
	logsDir  string

	cfgMu sync.Mutex
	cfg   Config
)

func isWindows() bool { return runtime.GOOS == "windows" }

func setupDirs() error {
	switch runtime.GOOS {
	case "windows":
		// Portable: everything next to vi-launcher.exe.
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		dataDir = filepath.Dir(exe)
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dataDir = filepath.Join(home, "Library", "Application Support", appName)
	default:
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dataDir = filepath.Join(home, "."+appName)
	}
	cfgPath = filepath.Join(dataDir, appName+".json")
	reposDir = filepath.Join(dataDir, "repos")
	cacheDir = filepath.Join(dataDir, "cache")
	logsDir = filepath.Join(dataDir, "logs")
	for _, d := range []string{dataDir, reposDir, cacheDir, logsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func loadConfig() {
	cfg = Config{Console: "series-x"}
	if isWindows() {
		cfg.GamePath = `D:\GTA6.Xbox.v1.0.2.1-CYBERLEEK`
	}
	if b, err := os.ReadFile(cfgPath); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			log.Printf("could not read %s (%v): starting with an empty list", cfgPath, err)
		}
	}
	if cfg.Console == "" {
		cfg.Console = "series-x"
	}
	kept := cfg.Forks[:0]
	for _, f := range cfg.Forks {
		if f != nil && f.Folder != "" {
			if f.ID == "" {
				f.ID = safeName(f.Folder)
			}
			kept = append(kept, f)
		}
	}
	cfg.Forks = kept
	// First start on Windows: offer a Neptune folder next to the launcher or at G:\Neptune_VI-main.
	if len(cfg.Forks) == 0 && isWindows() {
		for _, guess := range []string{filepath.Dir(dataDir), dataDir, `G:\Neptune_VI-main`} {
			if isFork(guess) {
				cfg.Forks = append(cfg.Forks, &Fork{ID: safeName(guess), Name: "Neptune (my folder)", Folder: guess, Local: true})
				break
			}
		}
	}
	saveConfigLocked()
}

func saveConfigLocked() {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	tmp := cfgPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err == nil {
		_ = os.Rename(tmp, cfgPath)
	}
}

func isFork(dir string) bool {
	return fileExists(filepath.Join(dir, "Cargo.toml")) && fileExists(filepath.Join(dir, "apps", "victory"))
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeName(s string) string { return strings.Trim(unsafeChars.ReplaceAllString(s, "_"), "_") }

func findFork(id string) *Fork {
	for _, f := range cfg.Forks {
		if f.ID == id {
			return f
		}
	}
	return nil
}

// ---------- fork status ----------

type ForkStatus struct {
	*Fork
	Downloaded bool   `json:"downloaded"`
	Commit     string `json:"commit"`
	Built      string `json:"built"`
	Launcher   string `json:"launcher"`
	DefaultArg string `json:"defaultArgs"`
}

func builtExe(f *Fork) string {
	return filepath.Join(f.Folder, "target", "release", "victory.exe")
}

func findScript(f *Fork) string {
	for _, rel := range scriptCandidates {
		p := filepath.Join(f.Folder, filepath.FromSlash(strings.ReplaceAll(rel, `\`, "/")))
		if fileExists(p) {
			return p
		}
	}
	return ""
}

func defaultArgs(script string) string {
	if strings.EqualFold(filepath.Base(script), "play-zm.ps1") {
		return "-SeriesX -Ram32"
	}
	return ""
}

func status(f *Fork) ForkStatus {
	st := ForkStatus{Fork: f}
	if !fileExists(f.Folder) {
		st.Commit, st.Built, st.Launcher = "not downloaded", "-", "-"
		return st
	}
	st.Downloaded = true
	st.Commit = "(local folder)"
	if fileExists(filepath.Join(f.Folder, ".git")) {
		if out, err := exec.Command("git", "-C", f.Folder, "log", "-1", "--format=%h %cs %s").Output(); err == nil {
			st.Commit = strings.TrimSpace(string(out))
		} else {
			st.Commit = "(git error)"
		}
	}
	if fi, err := os.Stat(builtExe(f)); err == nil {
		st.Built = fi.ModTime().Format("2006-01-02 15:04")
	} else {
		st.Built = "not built"
	}
	if s := findScript(f); s != "" {
		st.Launcher = filepath.Base(s)
		st.DefaultArg = defaultArgs(s)
	} else {
		st.Launcher = "victory.exe (direct)"
	}
	return st
}

// ---------- jobs ----------

// A step is either an external command or a function run in-process.
type step struct {
	title string
	cmd   *exec.Cmd
	fn    func(out func(string)) error
	// check turns a command's exit code into a verdict; nil: 0 is success.
	check func(code int, out func(string)) error
}

type Job struct {
	ID       int      `json:"id"`
	Title    string   `json:"title"`
	Running  bool     `json:"running"`
	Result   string   `json:"result"`
	Started  string   `json:"started"`
	Lines    []string `json:"lines"`
	mu       sync.Mutex
	cur      *exec.Cmd
	stopped  bool
	logFile  *os.File
	allLines []string
}

var (
	jobMu  sync.Mutex
	job    *Job
	jobSeq int
)

const keepLines = 3000

func (j *Job) add(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	line = strings.TrimRight(line, "\r\n")
	j.allLines = append(j.allLines, line)
	if len(j.allLines) > keepLines {
		j.allLines = j.allLines[len(j.allLines)-keepLines:]
	}
	if j.logFile != nil {
		fmt.Fprintln(j.logFile, line)
	}
}

func startJob(title string, steps []step) (*Job, error) {
	jobMu.Lock()
	defer jobMu.Unlock()
	if job != nil && job.Running {
		return nil, fmt.Errorf("%q is still running: wait for it or press Stop", job.Title)
	}
	jobSeq++
	j := &Job{ID: jobSeq, Title: title, Running: true, Started: time.Now().Format("15:04:05")}
	name := fmt.Sprintf("%s-%s.log", time.Now().Format("20060102-150405"), safeName(title))
	if f, err := os.Create(filepath.Join(logsDir, name)); err == nil {
		j.logFile = f
	}
	job = j
	go runSteps(j, steps)
	return j, nil
}

func runSteps(j *Job, steps []step) {
	result := "finished"
	defer func() {
		j.mu.Lock()
		j.Running = false
		j.Result = result
		j.cur = nil
		if j.logFile != nil {
			fmt.Fprintf(j.logFile, "== %s\n", result)
			j.logFile.Close()
		}
		j.mu.Unlock()
	}()
	for _, s := range steps {
		j.mu.Lock()
		stopped := j.stopped
		j.mu.Unlock()
		if stopped {
			result = "stopped"
			return
		}
		j.add("== " + s.title)
		var err error
		if s.fn != nil {
			err = s.fn(j.add)
		} else {
			err = runCmd(j, s)
		}
		if err != nil {
			j.add("!! " + err.Error())
			j.mu.Lock()
			if j.stopped {
				result = "stopped"
			} else {
				result = "failed: " + err.Error()
			}
			j.mu.Unlock()
			return
		}
	}
}

func runCmd(j *Job, s step) error {
	c := s.cmd
	pr, pw := io.Pipe()
	c.Stdout, c.Stderr = pw, pw
	prepareCmd(c)
	if err := c.Start(); err != nil {
		pw.Close()
		return fmt.Errorf("could not start %s: %v", filepath.Base(c.Path), err)
	}
	j.mu.Lock()
	j.cur = c
	j.mu.Unlock()
	done := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			j.add(stripANSI(sc.Text()))
		}
		close(done)
	}()
	err := c.Wait()
	pw.Close()
	<-done
	j.mu.Lock()
	j.cur = nil
	j.mu.Unlock()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			return err
		}
	}
	if s.check != nil {
		return s.check(code, j.add)
	}
	if code != 0 {
		return fmt.Errorf("%s ended with code %d", filepath.Base(c.Path), code)
	}
	return nil
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func stripANSI(s string) string { return ansi.ReplaceAllString(s, "") }

func stopJob() {
	jobMu.Lock()
	j := job
	jobMu.Unlock()
	if j == nil {
		return
	}
	j.mu.Lock()
	j.stopped = true
	c := j.cur
	j.mu.Unlock()
	if c != nil && c.Process != nil {
		killTree(c)
	}
}

// ---------- actions ----------

func gameRunning() bool {
	if !isWindows() {
		return false
	}
	out, err := exec.Command("tasklist", "/FI", "IMAGENAME eq victory.exe", "/NH").Output()
	return err == nil && strings.Contains(strings.ToLower(string(out)), "victory.exe")
}

func needTool(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err != nil {
		hints := map[string]string{
			"git":   "install Git from https://git-scm.com",
			"cargo": "install Rust from https://rustup.rs (and Visual Studio Build Tools)",
		}
		return "", fmt.Errorf("%s was not found: %s", name, hints[name])
	}
	return p, nil
}

func actUpdate(f *Fork) ([]step, string, error) {
	if f.Local || f.URL == "" {
		return nil, "", errors.New("this is a local folder: there is nothing to download")
	}
	git, err := needTool("git")
	if err != nil {
		return nil, "", err
	}
	if fileExists(filepath.Join(f.Folder, ".git")) {
		return []step{
			{title: "git fetch", cmd: exec.Command(git, "-C", f.Folder, "fetch", "--all", "--prune")},
			{title: "git pull", cmd: exec.Command(git, "-C", f.Folder, "pull", "--ff-only"), check: gitCheck},
			{title: "now at", cmd: exec.Command(git, "-C", f.Folder, "log", "-1", "--format=%h %cs %s")},
		}, "update " + f.Name, nil
	}
	args := []string{"clone", "--progress"}
	if f.Branch != "" {
		args = append(args, "--branch", f.Branch)
	}
	args = append(args, f.URL, f.Folder)
	return []step{
		{title: "git clone " + f.URL, cmd: exec.Command(git, args...), check: gitCheck},
		{title: "downloaded", cmd: exec.Command(git, "-C", f.Folder, "log", "-1", "--format=%h %cs %s")},
	}, "download " + f.Name, nil
}

// gitCheck explains the usual reasons git fails here.
func gitCheck(code int, out func(string)) error {
	if code == 0 {
		return nil
	}
	out("Tips: GitHub answers a repo that was deleted, renamed or made private by asking for a login, " +
		"so check the URL in a browser. A pull that can't fast-forward means local changes in the folder.")
	return fmt.Errorf("git ended with code %d", code)
}

func actBuild(f *Fork) ([]step, string, error) {
	if !isWindows() {
		return nil, "", errors.New("VIctory builds and runs only on Windows (it uses Direct3D 12)")
	}
	if !fileExists(filepath.Join(f.Folder, "Cargo.toml")) {
		return nil, "", errors.New("not downloaded yet (or no Cargo.toml in the folder)")
	}
	cargo, err := needTool("cargo")
	if err != nil {
		return nil, "", err
	}
	if gameRunning() {
		return nil, "", errors.New("victory.exe is running: close the game first")
	}
	exe := builtExe(f)
	steps := []step{
		{title: "keep the previous build", fn: func(out func(string)) error {
			if !fileExists(exe) {
				out("no previous build")
				return nil
			}
			if err := copyFile(exe, exe+".previous"); err != nil {
				return err
			}
			out("kept as victory.exe.previous")
			return nil
		}},
	}
	build := exec.Command(cargo, "build", "--release", "-p", "victory")
	build.Dir = f.Folder
	steps = append(steps, step{title: "cargo build --release -p victory", cmd: build})
	mp := filepath.Join(os.Getenv("ProgramFiles"), "Windows Defender", "MpCmdRun.exe")
	if fileExists(mp) {
		steps = append(steps, step{
			title: "Windows Defender scan of the new victory.exe",
			cmd:   exec.Command(mp, "-Scan", "-ScanType", "3", "-File", exe),
			check: func(code int, out func(string)) error {
				switch code {
				case 0:
					out("Defender: no threats found")
					return nil
				case 2:
					return errors.New("DEFENDER FOUND A THREAT IN THIS BUILD - do not launch it")
				default:
					out(fmt.Sprintf("Defender ended with code %d (no verdict)", code))
					return nil
				}
			},
		})
	}
	return steps, "build " + f.Name, nil
}

func forkEnv(f *Fork, extra map[string]string) []string {
	env := os.Environ()
	set := map[string]string{}
	if f.SeparateCache {
		c := filepath.Join(cacheDir, safeName(f.ID))
		_ = os.MkdirAll(c, 0o755)
		set["VICTORY_CACHE_DIR"] = c
	}
	for k, v := range extra {
		set[k] = v
	}
	for _, pair := range strings.Split(f.Env, ";") {
		if m := envPair.FindStringSubmatch(pair); m != nil {
			set[m[1]] = m[2]
		}
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+set[k])
	}
	return env
}

// ---------- the game ----------

const gameExeName = "game_scarlett_master.exe"

var (
	resolveMu    sync.Mutex
	resolvedFrom string
	resolvedExe  string
	resolvedNote string
	resolvedAt   time.Time
)

// resolveGame turns the game setting (the game's folder, or its game_scarlett_master.exe)
// into the executable to run. A folder is searched for game_scarlett_master.exe, in it first,
// then up to four folders down.
func resolveGame(setting string) (exe, note string) {
	p := filepath.Clean(strings.Trim(strings.TrimSpace(setting), `"`))
	if strings.TrimSpace(setting) == "" {
		return "", "set the folder of your game files"
	}
	resolveMu.Lock()
	defer resolveMu.Unlock()
	if p == resolvedFrom && time.Since(resolvedAt) < 20*time.Second {
		return resolvedExe, resolvedNote
	}
	exe, note = findGameExe(p)
	resolvedFrom, resolvedExe, resolvedNote, resolvedAt = p, exe, note, time.Now()
	return exe, note
}

func findGameExe(p string) (string, string) {
	fi, err := os.Stat(p)
	if err != nil {
		return "", "this folder does not exist (is the drive plugged in?)"
	}
	if !fi.IsDir() {
		if strings.EqualFold(filepath.Ext(p), ".exe") {
			return p, "found " + p
		}
		return "", "pick the game's folder (or its " + gameExeName + ")"
	}
	direct := filepath.Join(p, gameExeName)
	if fileExists(direct) {
		return direct, "found " + direct
	}
	var found string
	stop := errors.New("found")
	base := strings.Count(p, string(filepath.Separator))
	_ = filepath.WalkDir(p, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != p && (strings.HasPrefix(d.Name(), ".") || strings.Count(path, string(filepath.Separator))-base > 4) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(d.Name(), gameExeName) {
			found = path
			return stop
		}
		return nil
	})
	if found != "" {
		return found, "found " + found
	}
	return "", "no " + gameExeName + " in this folder or the folders under it"
}

// pickFolder shows the system's folder picker and returns the folder chosen ("" if cancelled).
func pickFolder(prompt string) (string, error) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		ps, err := exec.LookPath("powershell.exe")
		if err != nil {
			return "", errors.New("powershell.exe was not found: type the path instead")
		}
		script := "Add-Type -AssemblyName System.Windows.Forms;" +
			"$o = New-Object System.Windows.Forms.Form -Property @{TopMost=$true; ShowInTaskbar=$false; Opacity=0};" +
			"$d = New-Object System.Windows.Forms.FolderBrowserDialog;" +
			"$d.Description = '" + strings.ReplaceAll(prompt, "'", "''") + "'; $d.ShowNewFolderButton = $false;" +
			"if ($d.ShowDialog($o) -eq 'OK') { [Console]::Out.Write($d.SelectedPath) }"
		c = exec.Command(ps, "-NoProfile", "-STA", "-Command", script)
	case "darwin":
		c = exec.Command("osascript", "-e", `POSIX path of (choose folder with prompt "`+strings.ReplaceAll(prompt, `"`, `'`)+`")`)
	default:
		if _, err := exec.LookPath("zenity"); err != nil {
			return "", errors.New("no folder picker on this system: type the path instead")
		}
		c = exec.Command("zenity", "--file-selection", "--directory", "--title="+prompt)
	}
	prepareCmd(c)
	out, err := c.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", nil // cancelled
		}
		return "", err
	}
	dir := strings.TrimSpace(string(out))
	if runtime.GOOS == "darwin" && len(dir) > 1 {
		dir = strings.TrimRight(dir, "/")
	}
	return dir, nil
}

var envPair = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*?)\s*$`)

func actLaunch(f *Fork, warm bool, console string) ([]step, string, error) {
	if !isWindows() {
		return nil, "", errors.New("VIctory runs only on Windows (it uses Direct3D 12)")
	}
	cfgMu.Lock()
	setting := cfg.GamePath
	cfgMu.Unlock()
	resolveMu.Lock()
	resolvedFrom = "" // look again now
	resolveMu.Unlock()
	game, note := resolveGame(setting)
	if game == "" {
		return nil, "", fmt.Errorf("game: %s", note)
	}
	if gameRunning() {
		return nil, "", errors.New("victory.exe is already running: close the game first")
	}
	built := builtExe(f)
	args, err := splitArgs(f.LaunchArgs)
	if err != nil {
		return nil, "", err
	}
	title := "launch " + f.Name
	if script := findScript(f); script != "" {
		dir := filepath.Dir(script)
		nextTo := filepath.Join(dir, "victory.exe")
		if !fileExists(built) && !fileExists(nextTo) {
			return nil, "", errors.New("no victory.exe yet: press Build")
		}
		ps, err := exec.LookPath("powershell.exe")
		if err != nil {
			return nil, "", errors.New("powershell.exe was not found")
		}
		steps := []step{{title: "victory.exe next to " + filepath.Base(script), fn: func(out func(string)) error {
			if !strings.EqualFold(built, nextTo) && fileExists(built) {
				bi, _ := os.Stat(built)
				ni, err := os.Stat(nextTo)
				if err != nil || bi.ModTime().After(ni.ModTime()) {
					if err := copyFile(built, nextTo); err != nil {
						return err
					}
					out("copied the new build next to the launcher script")
					return nil
				}
			}
			out("up to date")
			return nil
		}}}
		cmdArgs := []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script, "-Game", game}
		if warm {
			cmdArgs = append(cmdArgs, "-Warm")
		}
		cmdArgs = append(cmdArgs, args...)
		c := exec.Command(ps, cmdArgs...)
		c.Dir = dir
		c.Env = forkEnv(f, nil)
		steps = append(steps, step{title: filepath.Base(script) + " " + strings.Join(cmdArgs[5:], " "), cmd: c})
		return steps, title, nil
	}
	if !fileExists(built) {
		return nil, "", errors.New("no victory.exe yet: press Build")
	}
	env := forkEnv(f, map[string]string{"VICTORY_GAME_DIR": filepath.Dir(game)})
	var steps []step
	if warm {
		w := exec.Command(built, "warm")
		w.Dir, w.Env = filepath.Dir(built), env
		steps = append(steps, step{title: "victory.exe warm", cmd: w})
	}
	runArgs := []string{"run", game, "--execute"}
	if console == "series-s" {
		runArgs = append(runArgs, "--console", "series-s")
	}
	runArgs = append(runArgs, args...)
	r := exec.Command(built, runArgs...)
	r.Dir, r.Env = filepath.Dir(built), env
	steps = append(steps, step{title: "victory.exe " + strings.Join(runArgs, " "), cmd: r})
	return steps, title, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := to + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Remove(to)
	return os.Rename(tmp, to)
}

// splitArgs splits a command line into arguments, keeping "quoted parts" together.
func splitArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	in := rune(0)
	has := false
	for _, r := range s {
		switch {
		case in != 0:
			if r == in {
				in = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			in, has = r, true
		case r == ' ' || r == '\t':
			if has {
				args = append(args, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if in != 0 {
		return nil, errors.New("launcher arguments: a quote is not closed")
	}
	if has {
		args = append(args, cur.String())
	}
	return args, nil
}

var repoURL = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`)
var treeURL = regexp.MustCompile(`^(https://github\.com/[^/]+/[^/#?]+)/tree/(.+)$`)

// addURLs adds every GitHub URL in text (separated by spaces, commas or new lines;
// "#branch" or "/tree/branch" picks a branch). Returns what it did, line by line.
func addURLs(text string) []string {
	var notes []string
	for _, u := range regexp.MustCompile(`[\s,;]+`).Split(strings.TrimSpace(text), -1) {
		if u == "" {
			continue
		}
		branch := ""
		if i := strings.Index(u, "#"); i >= 0 {
			u, branch = u[:i], u[i+1:]
		}
		if m := treeURL.FindStringSubmatch(u); m != nil {
			u = m[1]
			if branch == "" {
				branch = m[2]
			}
		}
		m := repoURL.FindStringSubmatch(u)
		if m == nil {
			notes = append(notes, "not a GitHub repo URL (https://github.com/owner/repo): "+u)
			continue
		}
		owner, repo := m[1], m[2]
		url := "https://github.com/" + owner + "/" + repo
		folderName := owner + "_" + repo
		if branch != "" {
			folderName += "_" + branch
		}
		folder := filepath.Join(reposDir, safeName(folderName))
		if findForkByFolder(folder) != nil {
			notes = append(notes, owner+"/"+repo+" is already in the list")
			continue
		}
		name := owner + "/" + repo
		for _, p := range presets {
			if strings.EqualFold(p.URL, url) && p.Branch == branch {
				name = p.Name
			}
		}
		cfg.Forks = append(cfg.Forks, &Fork{ID: safeName(folderName), Name: name, URL: url, Branch: branch, Folder: folder, SeparateCache: true})
		notes = append(notes, "added "+name+" - press Download / Update to get it")
	}
	saveConfigLocked()
	return notes
}

func findForkByFolder(folder string) *Fork {
	for _, f := range cfg.Forks {
		if strings.EqualFold(filepath.Clean(f.Folder), filepath.Clean(folder)) {
			return f
		}
	}
	return nil
}

func openInOS(target string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("explorer.exe", target).Start()
	case "darwin":
		return exec.Command("open", target).Start()
	default:
		return exec.Command("xdg-open", target).Start()
	}
}

func openBrowser(url string) {
	var err error
	switch runtime.GOOS {
	case "windows":
		err = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		err = exec.Command("open", url).Start()
	default:
		err = exec.Command("xdg-open", url).Start()
	}
	if err != nil {
		log.Printf("open %s in your browser", url)
	}
}

// ---------- HTTP ----------

type server struct {
	token string
	host  string
	quit  chan struct{}
}

func (s *server) guard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Only this computer, only our own page: the Host must be ours (DNS rebinding) and the
		// token must come in a header (a page elsewhere can't set it without our consent).
		if r.Host != s.host || r.Header.Get("X-VI-Token") != s.token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}

func fail(w http.ResponseWriter, err error) {
	writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
}

func okNotes(w http.ResponseWriter, notes ...string) {
	writeJSON(w, map[string]any{"ok": true, "notes": notes})
}

func (s *server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || r.Host != s.host {
			http.NotFound(w, r)
			return
		}
		b, _ := uiFiles.ReadFile("ui.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/api/state", s.guard(func(w http.ResponseWriter, r *http.Request) {
		cfgMu.Lock()
		forks := make([]*Fork, len(cfg.Forks))
		copy(forks, cfg.Forks)
		game, console := cfg.GamePath, cfg.Console
		cfgMu.Unlock()
		gameExe, gameNote := resolveGame(game)
		list := make([]ForkStatus, 0, len(forks))
		for _, f := range forks {
			list = append(list, status(f))
		}
		_, gitErr := exec.LookPath("git")
		_, cargoErr := exec.LookPath("cargo")
		writeJSON(w, map[string]any{
			"version": version, "platform": runtime.GOOS, "canRun": isWindows(),
			"gamePath": game, "gameExe": gameExe, "gameNote": gameNote, "console": console,
			"forks": list, "presets": presets, "dataDir": dataDir,
			"hasGit": gitErr == nil, "hasCargo": cargoErr == nil,
		})
	}))
	mux.HandleFunc("/api/job", s.guard(func(w http.ResponseWriter, r *http.Request) {
		jobMu.Lock()
		j := job
		jobMu.Unlock()
		if j == nil {
			writeJSON(w, map[string]any{"job": nil})
			return
		}
		j.mu.Lock()
		lines := j.allLines
		if len(lines) > 600 {
			lines = lines[len(lines)-600:]
		}
		snap := map[string]any{"id": j.ID, "title": j.Title, "running": j.Running, "result": j.Result,
			"started": j.Started, "lines": append([]string(nil), lines...)}
		j.mu.Unlock()
		writeJSON(w, map[string]any{"job": snap})
	}))
	post := func(path string, h func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc(path, s.guard(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "POST only", http.StatusMethodNotAllowed)
				return
			}
			h(w, r)
		}))
	}
	type req struct {
		ID            string `json:"id"`
		Text          string `json:"text"`
		Path          string `json:"path"`
		Args          string `json:"args"`
		Env           string `json:"env"`
		SeparateCache bool   `json:"separateCache"`
		Warm          bool   `json:"warm"`
		Console       string `json:"console"`
	}
	post("/api/game", func(w http.ResponseWriter, r *http.Request) {
		var q req
		if err := readJSON(r, &q); err != nil {
			fail(w, err)
			return
		}
		cfgMu.Lock()
		cfg.GamePath = strings.Trim(strings.TrimSpace(q.Path), `"`)
		if q.Console == "series-s" || q.Console == "series-x" {
			cfg.Console = q.Console
		}
		saveConfigLocked()
		cfgMu.Unlock()
		okNotes(w)
	})
	post("/api/add", func(w http.ResponseWriter, r *http.Request) {
		var q req
		if err := readJSON(r, &q); err != nil {
			fail(w, err)
			return
		}
		cfgMu.Lock()
		notes := addURLs(q.Text)
		cfgMu.Unlock()
		okNotes(w, notes...)
	})
	post("/api/addlocal", func(w http.ResponseWriter, r *http.Request) {
		var q req
		if err := readJSON(r, &q); err != nil {
			fail(w, err)
			return
		}
		dir := filepath.Clean(strings.Trim(strings.TrimSpace(q.Path), `"`))
		if !isFork(dir) {
			fail(w, fmt.Errorf("%s is not a VIctory fork folder (no Cargo.toml and apps\\victory)", dir))
			return
		}
		cfgMu.Lock()
		defer cfgMu.Unlock()
		if findForkByFolder(dir) != nil {
			fail(w, errors.New("that folder is already in the list"))
			return
		}
		cfg.Forks = append(cfg.Forks, &Fork{ID: safeName(dir), Name: filepath.Base(dir), Folder: dir, Local: true})
		saveConfigLocked()
		okNotes(w, "added local folder "+dir)
	})
	post("/api/remove", func(w http.ResponseWriter, r *http.Request) {
		var q req
		if err := readJSON(r, &q); err != nil {
			fail(w, err)
			return
		}
		cfgMu.Lock()
		defer cfgMu.Unlock()
		kept := cfg.Forks[:0]
		var gone *Fork
		for _, f := range cfg.Forks {
			if f.ID == q.ID {
				gone = f
				continue
			}
			kept = append(kept, f)
		}
		cfg.Forks = kept
		saveConfigLocked()
		if gone == nil {
			fail(w, errors.New("no such fork"))
			return
		}
		okNotes(w, "removed "+gone.Name+" from the list (its folder is left on disk: "+gone.Folder+")")
	})
	post("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		var q req
		if err := readJSON(r, &q); err != nil {
			fail(w, err)
			return
		}
		cfgMu.Lock()
		defer cfgMu.Unlock()
		f := findFork(q.ID)
		if f == nil {
			fail(w, errors.New("no such fork"))
			return
		}
		f.LaunchArgs, f.ArgsSet, f.Env, f.SeparateCache = q.Args, true, q.Env, q.SeparateCache
		saveConfigLocked()
		okNotes(w)
	})
	action := func(path string, make func(f *Fork, q req) ([]step, string, error)) {
		post(path, func(w http.ResponseWriter, r *http.Request) {
			var q req
			if err := readJSON(r, &q); err != nil {
				fail(w, err)
				return
			}
			cfgMu.Lock()
			f := findFork(q.ID)
			var fc Fork
			if f != nil {
				fc = *f
				if !fc.ArgsSet {
					fc.LaunchArgs = defaultArgs(findScript(f))
				}
			}
			cfgMu.Unlock()
			if f == nil {
				fail(w, errors.New("pick a fork first"))
				return
			}
			steps, title, err := make(&fc, q)
			if err != nil {
				fail(w, err)
				return
			}
			if _, err := startJob(title, steps); err != nil {
				fail(w, err)
				return
			}
			okNotes(w, title+" started")
		})
	}
	action("/api/update", func(f *Fork, q req) ([]step, string, error) { return actUpdate(f) })
	action("/api/build", func(f *Fork, q req) ([]step, string, error) { return actBuild(f) })
	action("/api/launch", func(f *Fork, q req) ([]step, string, error) { return actLaunch(f, q.Warm, q.Console) })
	post("/api/pick", func(w http.ResponseWriter, r *http.Request) {
		var q req
		if err := readJSON(r, &q); err != nil {
			fail(w, err)
			return
		}
		prompt := "Pick the folder with your game files (game_scarlett_master.exe)"
		if q.Text == "fork" {
			prompt = "Pick a fork folder (the one with Cargo.toml)"
		}
		dir, err := pickFolder(prompt)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "path": dir})
	})
	post("/api/stop", func(w http.ResponseWriter, r *http.Request) { stopJob(); okNotes(w, "stopping") })
	post("/api/open", func(w http.ResponseWriter, r *http.Request) {
		var q req
		if err := readJSON(r, &q); err != nil {
			fail(w, err)
			return
		}
		cfgMu.Lock()
		target := ""
		if q.ID == "logs" {
			target = logsDir
		} else if f := findFork(q.ID); f != nil {
			target = f.Folder
		}
		cfgMu.Unlock()
		if target == "" || !fileExists(target) {
			fail(w, errors.New("that folder does not exist yet"))
			return
		}
		if err := openInOS(target); err != nil {
			fail(w, err)
			return
		}
		okNotes(w)
	})
	post("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		okNotes(w, "vi-launcher has stopped. You can close this tab.")
		go func() { time.Sleep(300 * time.Millisecond); close(s.quit) }()
	})
	return mux
}

// ---------- single instance ----------

type instance struct {
	URL string `json:"url"`
	PID int    `json:"pid"`
}

func instancePath() string { return filepath.Join(dataDir, "running.json") }

// openExisting opens the page of a vi-launcher that is already running, if there is one.
func openExisting() bool {
	b, err := os.ReadFile(instancePath())
	if err != nil {
		return false
	}
	var in instance
	if json.Unmarshal(b, &in) != nil || in.URL == "" {
		return false
	}
	host := strings.TrimPrefix(in.URL, "http://")
	if i := strings.Index(host, "/"); i >= 0 {
		host = host[:i]
	}
	c, err := net.DialTimeout("tcp", host, 500*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	openBrowser(in.URL)
	return true
}

func main() {
	log.SetFlags(0)
	if err := setupDirs(); err != nil {
		log.Fatalf("vi-launcher: cannot create its folders: %v", err)
	}
	noBrowser := len(os.Args) > 1 && os.Args[1] == "--no-browser"
	if !noBrowser && openExisting() {
		log.Printf("vi-launcher is already running: opened its page")
		return
	}
	cfgMu.Lock()
	loadConfig()
	cfgMu.Unlock()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("vi-launcher: cannot listen on 127.0.0.1: %v", err)
	}
	tok := make([]byte, 24)
	if _, err := rand.Read(tok); err != nil {
		log.Fatal(err)
	}
	s := &server{token: hex.EncodeToString(tok), host: ln.Addr().String(), quit: make(chan struct{})}
	url := fmt.Sprintf("http://%s/#%s", s.host, s.token)
	b, _ := json.Marshal(instance{URL: url, PID: os.Getpid()})
	_ = os.WriteFile(instancePath(), b, 0o600)

	srv := &http.Server{Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	fmt.Printf("vi-launcher %s\nControl page: %s\nData folder: %s\nClose this window (or press Quit on the page) to stop.\n", version, url, dataDir)
	if !noBrowser {
		openBrowser(url)
	}
	<-s.quit
	stopJob()
	_ = os.Remove(instancePath())
	_ = srv.Close()
}
