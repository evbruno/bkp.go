package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/evbruno/bkp.go/internal/config"
	"github.com/evbruno/bkp.go/internal/store"
)

// Result is the outcome of a single project (or the orchestrator self-backup).
type Result struct {
	Project  string
	BaseDir  string // directory the source file lives in (the target's dir, for the orchestrator)
	FileName string // base name of the source file, e.g. "production1.sqlite3"
	Artifact string // what {{file}} expanded to in command (e.g. "production1.sqlite3.20260708T193000Z.gz"); empty if command never ran
	SHA1     string // sha1 of the uncompressed source file; empty if never computed (dry-run, stat failure, orchestrator)
	Status   string // "ok" | "error" | "dry-run" | "skipped"
	Error    string
	Duration time.Duration
}

// Options controls a single Run invocation.
type Options struct {
	DryRun bool
	// Progress, if set, is called as each project moves through its steps.
	// Projects run concurrently, so it may be called from several goroutines
	// at once; calls are serialized by Run.
	Progress func(project, msg string)
}

// Run executes every project concurrently, then the self-backup if enabled
// (after all projects, so the orchestrator DB holds this run's rows). A
// failing project does not stop the run; the returned slice always has one
// entry per project, in config order (plus one for the orchestrator, if
// backup_self is set).
func Run(cfg *config.Config, st *store.Store, opts Options) []Result {
	if opts.Progress != nil {
		var mu sync.Mutex
		progress := opts.Progress
		opts.Progress = func(project, msg string) {
			mu.Lock()
			defer mu.Unlock()
			progress(project, msg)
		}
	}

	results := make([]Result, len(cfg.Projects))

	var wg sync.WaitGroup
	for i, p := range cfg.Projects {
		wg.Add(1)
		go func(i int, p config.Project) {
			defer wg.Done()
			opts.report(p.Name, "started")
			r := runProject(p, st, opts)
			r.BaseDir = p.BaseDir
			opts.reportDone(r)
			results[i] = r
		}(i, p)
	}
	wg.Wait()

	if cfg.BackupSelfEnabled() {
		opts.report("orchestrator", "started")
		r := runSelf(cfg, st, opts)
		r.BaseDir = filepath.Dir(cfg.Target)
		opts.reportDone(r)
		results = append(results, r)
	}

	return results
}

func (o Options) report(project, format string, args ...any) {
	if o.Progress != nil {
		o.Progress(project, fmt.Sprintf(format, args...))
	}
}

func (o Options) reportDone(r Result) {
	if r.Error != "" {
		o.report(r.Project, "%s in %s: %s", r.Status, r.Duration.Round(time.Millisecond), r.Error)
		return
	}
	o.report(r.Project, "%s in %s", r.Status, r.Duration.Round(time.Millisecond))
}

func runProject(p config.Project, st *store.Store, opts Options) Result {
	start := time.Now()
	if p.File == "" {
		return runCommandProject(p, st, opts, start)
	}
	sourcePath := filepath.Join(p.BaseDir, p.File)
	var sent string // set once command is about to run

	fail := func(err error, fileSize int64, compressedSize *int64, sha1sum string) Result {
		duration := time.Since(start)
		_ = st.InsertLog(store.LogRow{
			Timestamp:      start,
			Project:        p.Name,
			FilePath:       sourcePath,
			FileSize:       fileSize,
			CompressedSize: compressedSize,
			Status:         "error",
			Error:          err.Error(),
			DurationMs:     duration.Milliseconds(),
			SHA1:           sha1sum,
		})
		return Result{Project: p.Name, FileName: p.File, Artifact: sent, SHA1: sha1sum, Status: "error", Error: err.Error(), Duration: duration}
	}

	info, err := os.Stat(sourcePath)
	if err != nil {
		return fail(fmt.Errorf("stat source file: %w", err), 0, nil, "")
	}
	isDir := info.IsDir()
	fileSize := info.Size()
	if isDir {
		if fileSize, err = dirSize(sourcePath); err != nil {
			return fail(fmt.Errorf("stat source dir: %w", err), 0, nil, "")
		}
	}

	if opts.DryRun {
		return Result{Project: p.Name, FileName: p.File, Status: "dry-run", Duration: time.Since(start)}
	}

	opts.report(p.Name, "hashing %s", p.File)
	var sha1sum string
	if isDir {
		sha1sum, err = sha1Dir(sourcePath)
	} else {
		sha1sum, err = sha1File(sourcePath)
	}
	if err != nil {
		return fail(fmt.Errorf("hash source file: %w", err), fileSize, nil, "")
	}

	if p.SkipUnchangedEnabled() {
		lastSHA1, found, err := st.LatestOKSHA1(p.Name)
		if err != nil {
			return fail(fmt.Errorf("checking last backup: %w", err), fileSize, nil, sha1sum)
		}
		if found && lastSHA1 == sha1sum {
			duration := time.Since(start)
			if err := st.InsertLog(store.LogRow{
				Timestamp:  start,
				Project:    p.Name,
				FilePath:   sourcePath,
				FileSize:   fileSize,
				Status:     "skipped",
				DurationMs: duration.Milliseconds(),
				SHA1:       sha1sum,
			}); err != nil {
				return Result{Project: p.Name, FileName: p.File, SHA1: sha1sum, Status: "error", Error: err.Error(), Duration: duration}
			}
			return Result{Project: p.Name, FileName: p.File, SHA1: sha1sum, Status: "skipped", Duration: duration}
		}
	}

	artifact := p.File
	var compressedSize *int64
	var gzPath string

	if p.CompressEnabled() {
		// A directory is archived as <dir>.tar.gz, next to it in base_dir.
		stem, ext := p.File, ".gz"
		if isDir {
			stem, ext = filepath.Base(sourcePath), ".tar.gz"
		}
		gzName := stem + ext
		if p.TimestampEnabled() {
			gzName = fmt.Sprintf("%s.%s%s", stem, isoTimestamp(start), ext)
		}
		gzPath = filepath.Join(p.BaseDir, gzName)

		opts.report(p.Name, "compressing to %s", gzName)
		var size int64
		if isDir {
			size, err = tarGzDir(sourcePath, gzPath)
		} else {
			size, err = gzipFile(sourcePath, gzPath)
		}
		if err != nil {
			return fail(fmt.Errorf("compress: %w", err), fileSize, nil, sha1sum)
		}
		compressedSize = &size
		artifact = gzName
	}

	sent = artifact
	cmd := substitute(p.Command, artifact)
	opts.report(p.Name, "running command with %s", artifact)
	if err := runShell(cmd, p.BaseDir); err != nil {
		return fail(fmt.Errorf("command failed: %w", err), fileSize, compressedSize, sha1sum)
	}

	if p.CompressEnabled() && !p.KeepCompressedEnabled() {
		if err := os.Remove(gzPath); err != nil {
			return fail(fmt.Errorf("removing compressed artifact: %w", err), fileSize, compressedSize, sha1sum)
		}
	}

	duration := time.Since(start)
	if err := st.InsertLog(store.LogRow{
		Timestamp:      start,
		Project:        p.Name,
		FilePath:       sourcePath,
		FileSize:       fileSize,
		CompressedSize: compressedSize,
		Status:         "ok",
		DurationMs:     duration.Milliseconds(),
		SHA1:           sha1sum,
	}); err != nil {
		return Result{Project: p.Name, FileName: p.File, Artifact: sent, SHA1: sha1sum, Status: "error", Error: err.Error(), Duration: duration}
	}

	return Result{Project: p.Name, FileName: p.File, Artifact: sent, SHA1: sha1sum, Status: "ok", Duration: duration}
}

// runCommandProject runs a self-contained backup command that creates and
// transfers its own artifact. It intentionally has no source-file hash.
func runCommandProject(p config.Project, st *store.Store, opts Options, start time.Time) Result {
	if opts.DryRun {
		return Result{Project: p.Name, Status: "dry-run", Duration: time.Since(start)}
	}
	if p.TrackFile != "" {
		return runTrackedCommandProject(p, st, opts, start)
	}
	opts.report(p.Name, "running command")
	err := runShell(p.Command, p.BaseDir)
	duration := time.Since(start)
	status, message := "ok", ""
	if err != nil {
		status, message = "error", fmt.Sprintf("command failed: %v", err)
	}
	if logErr := st.InsertLog(store.LogRow{
		Timestamp: start, Project: p.Name, Status: status, Error: message,
		DurationMs: duration.Milliseconds(),
	}); logErr != nil {
		return Result{Project: p.Name, Status: "error", Error: logErr.Error(), Duration: duration}
	}
	return Result{Project: p.Name, Status: status, Error: message, Duration: duration}
}

// runTrackedCommandProject generates an artifact, hashes it, and only invokes
// the transfer command when its contents differ from the last successful run.
func runTrackedCommandProject(p config.Project, st *store.Store, opts Options, start time.Time) Result {
	sourcePath := p.TrackFile
	if !filepath.IsAbs(sourcePath) {
		sourcePath = filepath.Join(p.BaseDir, sourcePath)
	}
	fail := func(err error, size int64, sum string) Result {
		duration := time.Since(start)
		_ = st.InsertLog(store.LogRow{
			Timestamp: start, Project: p.Name, FilePath: sourcePath,
			FileSize: size, Status: "error", Error: err.Error(),
			DurationMs: duration.Milliseconds(), SHA1: sum,
		})
		return Result{Project: p.Name, FileName: filepath.Base(sourcePath), SHA1: sum, Status: "error", Error: err.Error(), Duration: duration}
	}

	opts.report(p.Name, "running prepare_command")
	if err := runShell(p.PrepareCommand, p.BaseDir); err != nil {
		return fail(fmt.Errorf("prepare_command failed: %w", err), 0, "")
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		return fail(fmt.Errorf("stat tracked file: %w", err), 0, "")
	}
	if info.IsDir() {
		return fail(fmt.Errorf("track_file must be a regular file, got directory: %s", sourcePath), 0, "")
	}
	sum, err := sha1File(sourcePath)
	if err != nil {
		return fail(fmt.Errorf("hash tracked file: %w", err), info.Size(), "")
	}
	if p.SkipUnchangedEnabled() {
		lastSHA1, found, err := st.LatestOKSHA1(p.Name)
		if err != nil {
			return fail(fmt.Errorf("checking last backup: %w", err), info.Size(), sum)
		}
		if found && lastSHA1 == sum {
			duration := time.Since(start)
			if err := st.InsertLog(store.LogRow{
				Timestamp: start, Project: p.Name, FilePath: sourcePath,
				FileSize: info.Size(), Status: "skipped",
				DurationMs: duration.Milliseconds(), SHA1: sum,
			}); err != nil {
				return Result{Project: p.Name, FileName: filepath.Base(sourcePath), SHA1: sum, Status: "error", Error: err.Error(), Duration: duration}
			}
			return Result{Project: p.Name, FileName: filepath.Base(sourcePath), SHA1: sum, Status: "skipped", Duration: duration}
		}
	}

	opts.report(p.Name, "running command for changed file")
	if err := runShell(p.Command, p.BaseDir); err != nil {
		return fail(fmt.Errorf("command failed: %w", err), info.Size(), sum)
	}
	duration := time.Since(start)
	if err := st.InsertLog(store.LogRow{
		Timestamp: start, Project: p.Name, FilePath: sourcePath,
		FileSize: info.Size(), Status: "ok",
		DurationMs: duration.Milliseconds(), SHA1: sum,
	}); err != nil {
		return Result{Project: p.Name, FileName: filepath.Base(sourcePath), SHA1: sum, Status: "error", Error: err.Error(), Duration: duration}
	}
	return Result{Project: p.Name, FileName: filepath.Base(sourcePath), SHA1: sum, Status: "ok", Duration: duration}
}

func runSelf(cfg *config.Config, st *store.Store, opts Options) Result {
	const project = "orchestrator"
	start := time.Now()
	fileName := filepath.Base(cfg.Target)

	if opts.DryRun {
		return Result{Project: project, FileName: fileName, Status: "dry-run", Duration: time.Since(start)}
	}

	var fileSize int64
	if info, err := os.Stat(cfg.Target); err == nil {
		fileSize = info.Size()
	}

	// Logged before self_command runs, per PLAN.md: the copied DB is
	// consistent-ish since the row for this very run is already present.
	if err := st.InsertLog(store.LogRow{
		Timestamp: start,
		Project:   project,
		FilePath:  cfg.Target,
		FileSize:  fileSize,
		Status:    "ok",
	}); err != nil {
		return Result{Project: project, FileName: fileName, Status: "error", Error: err.Error(), Duration: time.Since(start)}
	}

	targetDir := filepath.Dir(cfg.Target)
	opts.report(project, "running self_command")
	if err := runShell(cfg.SelfCommand, targetDir); err != nil {
		return Result{Project: project, FileName: fileName, Status: "error", Error: err.Error(), Duration: time.Since(start)}
	}

	return Result{Project: project, FileName: fileName, Status: "ok", Duration: time.Since(start)}
}

// isoTimestamp formats t as basic-format ISO 8601 UTC (e.g. 20260708T195149Z)
// suitable for filenames: no colons or other separators shells/filesystems
// treat specially, while still being unambiguously ISO 8601.
func isoTimestamp(t time.Time) string {
	return t.UTC().Format("20060102T150405Z")
}

func substitute(command, artifact string) string {
	if strings.Contains(command, "{{file}}") {
		return strings.ReplaceAll(command, "{{file}}", artifact)
	}
	return command
}

func runShell(command, dir string) error {
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = dir

	var stderr bytes.Buffer
	cmd.Stdout = os.Stdout
	cmd.Stderr = io.MultiWriter(os.Stderr, &stderr)

	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

// sha1File returns the hex-encoded sha1 of the file at path's uncompressed
// contents, used to detect an unchanged source file across runs.
func sha1File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// dirSize returns the total size of the regular files under dir.
func dirSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// sha1Dir returns a hex-encoded sha1 over dir's tree: every entry's relative
// path, plus file contents (or symlink targets), in lexical walk order. Any
// added, removed, renamed or modified entry changes the result.
func sha1Dir(dir string) (string, error) {
	h := sha1.New()
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%s\x00", d.Type().String(), filepath.ToSlash(rel))

		switch {
		case d.Type()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s\x00", target)
		case d.Type().IsRegular():
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			if _, err := io.Copy(h, f); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// tarGzDir writes dir as a gzip'd tarball to dst, with entries rooted at
// dir's base name (so extracting it recreates the directory), and returns
// the size of dst. Only directories, regular files and symlinks are stored.
func tarGzDir(dir, dst string) (int64, error) {
	out, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	defer out.Close()

	gw := gzip.NewWriter(out)
	tw := tar.NewWriter(gw)
	root := filepath.Base(dir)

	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dst {
			return nil
		}
		mode := d.Type()
		if !mode.IsDir() && !mode.IsRegular() && mode&os.ModeSymlink == 0 {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		var link string
		if mode&os.ModeSymlink != 0 {
			if link, err = os.Readlink(path); err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(filepath.Join(root, rel))
		if mode.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}

		if mode.IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			if _, err := io.Copy(tw, f); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		err = tw.Close()
	}
	if cerr := gw.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}

	info, err := out.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func gzipFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	defer out.Close()

	gw := gzip.NewWriter(out)
	if _, err := io.Copy(gw, in); err != nil {
		gw.Close()
		return 0, err
	}
	if err := gw.Close(); err != nil {
		return 0, err
	}

	info, err := out.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
