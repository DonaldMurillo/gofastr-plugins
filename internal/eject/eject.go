package eject

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/internal/registry"
)

type Options struct {
	Plugin      string
	ProjectRoot string
	DestModule  string
	DestDir     string
	WithTests   bool
	WithJS      bool
	Force       bool
}

type Status int

const (
	StatusCreate Status = iota
	StatusUpdate
	StatusUnchanged
	StatusConflict
)

var statusNames = [...]string{StatusCreate: "create", StatusUpdate: "update", StatusUnchanged: "unchanged", StatusConflict: "conflict"}

func (s Status) String() string {
	if int(s) >= 0 && int(s) < len(statusNames) {
		return statusNames[s]
	}
	return "?"
}

type File struct {
	Rel      string
	Src      string
	Status   Status
	Content  []byte
	Upstream []byte
}

type Plan struct {
	Plugin  string
	Version string
	Dir     string
	Files   []File
}

func sha256hex(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

func walkPluginFiles(src fs.FS, p registry.Plugin, o Options, fn func(rel, srcPath string, upstream, content []byte) error) (string, error) {
	srcDir, err := srcDirOf(p.ModulePath)
	if err != nil {
		return "", err
	}
	destImport := destImportPath(o, srcDir)
	planDir := path.Join(path.Clean(o.DestDir), srcDir)
	err = fs.WalkDir(src, srcDir, func(sp string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(sp, srcDir+"/")
		base := d.Name()
		if (!o.WithTests && strings.HasSuffix(base, "_test.go")) || (!o.WithJS && strings.HasPrefix(rel, "js/")) {
			return nil
		}
		upstream, err := fs.ReadFile(src, sp)
		if err != nil {
			return fmt.Errorf("eject: reading %s: %w", sp, err)
		}
		content := upstream
		if strings.HasSuffix(base, ".go") {
			if content, err = rewriteGo(upstream, srcDir, destImport, sp); err != nil {
				return err
			}
		}
		return fn(path.Join(planDir, rel), sp, upstream, content)
	})
	return planDir, err
}

func BuildPlan(src fs.FS, p registry.Plugin, o Options, lock *Lock) (*Plan, error) {
	var lockPlugin *LockPlugin
	if lock != nil {
		lockPlugin = lock.Plugins[p.Name]
	}
	plan := &Plan{Plugin: p.Name, Version: p.Version}
	planDir, err := walkPluginFiles(src, p, o, func(rel, sp string, upstream, content []byte) error {
		plan.Files = append(plan.Files, File{
			Rel:      rel,
			Src:      sp,
			Status:   classify(o, lockPlugin, rel, content),
			Content:  content,
			Upstream: upstream,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	plan.Dir = planDir
	if len(plan.Files) == 0 {
		srcDir, _ := srcDirOf(p.ModulePath)
		return nil, fmt.Errorf("eject: plugin %s has no files under %s/ in the source tree", p.Name, srcDir)
	}
	if err := ensureNoGofastrPluginsRefs(plan.Files); err != nil {
		return nil, err
	}
	return plan, nil
}

func classify(o Options, lp *LockPlugin, rel string, content []byte) Status {
	diskHash, onDisk := diskFileHash(o, rel)
	entry := lpEntry(lp, rel)
	if !onDisk {
		if entry != nil {
			return StatusUpdate
		}
		return StatusCreate
	}
	if entry == nil || diskHash != entry.Vendored {
		return StatusConflict
	}
	if diskHash == sha256hex(content) {
		return StatusUnchanged
	}
	return StatusUpdate
}

func readDiskFile(o Options, rel string) ([]byte, error) {
	return os.ReadFile(filepath.Join(o.ProjectRoot, filepath.FromSlash(rel)))
}

func diskFileHash(o Options, rel string) (string, bool) {
	b, err := readDiskFile(o, rel)
	if err != nil {
		return "", false
	}
	return sha256hex(b), true
}

func (plan *Plan) Apply(o Options, lock *Lock, cliVersion string) error {
	var conflicts []string
	for _, f := range plan.Files {
		if f.Status == StatusConflict {
			conflicts = append(conflicts, f.Rel)
		}
	}
	if len(conflicts) > 0 && !o.Force {
		return fmt.Errorf("eject: refusing to overwrite %d file(s) you have edited (pass --force to clobber them):\n  %s",
			len(conflicts), strings.Join(conflicts, "\n  "))
	}
	for _, f := range plan.Files {
		if f.Status != StatusUnchanged {
			if err := writeFileAtomic(o, f); err != nil {
				return err
			}
		}
	}
	recordPlanInLock(lock, plan, o, cliVersion, time.Now().UTC().Format(time.RFC3339))
	return SaveLock(filepath.Join(o.ProjectRoot, LockFileName), lock)
}

func writeAtomic(dst string, data []byte, mode os.FileMode, pattern string) error {
	dir := filepath.Dir(dst)
	if dir == "" {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("eject: mkdir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return fmt.Errorf("eject: temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("eject: writing %s: %w", dst, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return fmt.Errorf("eject: chmod %s: %w", dst, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("eject: closing %s: %w", dst, err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return fmt.Errorf("eject: renaming %s into place: %w", dst, err)
	}
	return nil
}

func writeFileAtomic(o Options, f File) error {
	mode := os.FileMode(0o644)
	if strings.HasSuffix(f.Rel, ".sh") {
		mode = 0o755
	}
	return writeAtomic(filepath.Join(o.ProjectRoot, filepath.FromSlash(f.Rel)), f.Content, mode, ".gofastr-eject-*")
}

func recordPlanInLock(lock *Lock, plan *Plan, o Options, cliVersion, ejectedAt string) {
	if lock == nil {
		return
	}
	if lock.Plugins == nil {
		lock.Plugins = map[string]*LockPlugin{}
	}
	files := make(map[string]*FileHashes, len(plan.Files))
	for _, f := range plan.Files {
		files[f.Rel] = &FileHashes{Upstream: sha256hex(f.Upstream), Vendored: sha256hex(f.Content)}
	}
	lock.Plugins[plan.Plugin] = &LockPlugin{
		Version:     plan.Version,
		EjectedFrom: cliVersion,
		EjectedAt:   ejectedAt,
		Dir:         plan.Dir,
		WithTests:   o.WithTests,
		WithJS:      o.WithJS,
		Files:       files,
	}
	lock.Source = SourceModulePath
	lock.Dir = path.Clean(o.DestDir)
	if lock.Version == "" {
		lock.Version = LockVersion
	}
}
