// Command extension runs the SPA plugin through GoFastr's CLI plugin protocol.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/DonaldMurillo/gofastr/codegen"
	"github.com/DonaldMurillo/gofastr/core/cliplugin"
	"github.com/DonaldMurillo/gofastr/core/settings"
	coreyaml "github.com/DonaldMurillo/gofastr/core/yaml"
)

const devURLEnv = "GOFASTR_NODE_DEV_URL"

type config struct {
	FrontendDir string `json:"frontendDir"`
	DevURL      string `json:"devURL"`
	DevScript   string `json:"devScript"`
	BuildScript string `json:"buildScript"`
	devAddr     string
}

var manifest = cliplugin.Manifest{
	ProtocolVersion: cliplugin.ProtocolVersion,
	Name:            "spa",
	Version:         "v0.1.0",
	Summary:         "Run a frontend alongside a GoFastr app",
	Hooks:           []cliplugin.HookSpec{{Phase: cliplugin.HookPre, Command: "build"}},
	Overrides:       []string{"dev"},
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if handled, err := cliplugin.MaybeServeManifest(args, os.Stdout, manifest); handled {
		return exitCode(err)
	}
	inv := cliplugin.InvocationFromEnv()
	switch {
	case inv.Mode == cliplugin.ModeOverride && inv.TargetCommand == "dev",
		inv.Mode == cliplugin.ModeHook && inv.HookPhase == cliplugin.HookPre && inv.TargetCommand == "build":
	default:
		return exitCode(errors.New("configure the SPA plugin in gofastr.settings.yml and run gofastr dev or gofastr build"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	err := workflow(ctx, inv, args)
	if ctx.Err() != nil {
		return 0
	}
	return exitCode(err)
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintln(os.Stderr, "spa:", err)
	var status *exec.ExitError
	if errors.As(err, &status) && status.ExitCode() > 0 {
		return status.ExitCode()
	}
	return 1
}

func workflow(ctx context.Context, inv cliplugin.Invocation, args []string) error {
	cfg, err := projectConfig(inv.ProjectRoot, inv.PluginName)
	if err != nil {
		return err
	}
	dir := filepath.Join(inv.ProjectRoot, cfg.FrontendDir)
	if _, err := os.Stat(filepath.Join(dir, "package.json")); err != nil {
		return fmt.Errorf("frontendDir must contain package.json: %w", err)
	}
	if err := installDependencies(ctx, dir); err != nil {
		return fmt.Errorf("npm ci: %w", err)
	}
	if inv.TargetCommand == "build" {
		cmd, err := npmCommand(dir, "run", cfg.BuildScript)
		if err != nil {
			return err
		}
		if err := runChild(ctx, cmd); err != nil {
			return fmt.Errorf("build frontend: %w", err)
		}
		return nil
	}
	return runDev(ctx, dir, cfg, args)
}

func projectConfig(root, name string) (config, error) {
	file, err := settings.Load(filepath.Join(root, settings.FileName))
	if err != nil {
		return config{}, err
	}
	plugins := file.Section("plugins")
	if plugins != nil && plugins.Kind == coreyaml.List {
		for _, plugin := range plugins.List {
			if plugin.Kind == coreyaml.Map && codegen.AnyValue(plugin.Map["name"]) == name {
				values, _ := codegen.AnyValue(plugin.Map["config"]).(map[string]any)
				return loadConfig(values)
			}
		}
	}
	return config{}, fmt.Errorf("plugin %q was not found in %s", name, file.Path)
}

func loadConfig(values map[string]any) (config, error) {
	cfg := config{
		FrontendDir: "frontend", DevURL: "http://127.0.0.1:5173",
		DevScript: "dev", BuildScript: "build",
	}
	if values != nil {
		data, err := json.Marshal(values)
		if err != nil {
			return cfg, err
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&cfg); err != nil {
			return cfg, err
		}
	}
	if cfg.DevScript == "" || strings.HasPrefix(cfg.DevScript, "-") ||
		cfg.BuildScript == "" || strings.HasPrefix(cfg.BuildScript, "-") {
		return cfg, errors.New("devScript and buildScript must name npm scripts")
	}
	if !filepath.IsLocal(cfg.FrontendDir) {
		return cfg, fmt.Errorf("frontendDir %q must be relative to the settings file", cfg.FrontendDir)
	}
	u, err := url.Parse(cfg.DevURL)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		strings.Contains(cfg.DevURL, "#") || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return cfg, errors.New("devURL must be a loopback HTTP origin with an explicit port")
	}
	host, port := u.Hostname(), u.Port()
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		return cfg, errors.New("devURL must be a loopback HTTP origin with an explicit port")
	}
	cfg.DevURL = strings.TrimSuffix(cfg.DevURL, "/")
	cfg.devAddr = u.Host
	return cfg, nil
}

func installDependencies(ctx context.Context, dir string) error {
	for _, name := range []string{"npm-shrinkwrap.json", "package-lock.json"} {
		lockPath := filepath.Join(dir, name)
		_, err := os.Stat(lockPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		guard, err := lockDependencyInstall(ctx, dir)
		if err != nil {
			return err
		}
		defer guard.Close()
		lock, err := os.ReadFile(lockPath)
		if err != nil {
			return err
		}
		pkg, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			return err
		}
		modules := filepath.Join(dir, "node_modules")
		stamp := filepath.Join(modules, ".gofastr-spa-deps")
		fingerprint, err := dependencyState(lock, pkg, modules)
		if err != nil {
			return err
		}
		installed, err := os.ReadFile(stamp)
		if err == nil && string(installed) == fingerprint {
			return nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		cmd, err := npmCommand(dir, "ci", "--include=dev")
		if err != nil {
			return err
		}
		if err := runChild(ctx, cmd); err != nil {
			return err
		}
		if err := os.MkdirAll(modules, 0o755); err != nil {
			return err
		}
		fingerprint, err = dependencyState(lock, pkg, modules)
		if err != nil {
			return err
		}
		return os.WriteFile(stamp, []byte(fingerprint), 0o644)
	}
	return nil
}

func dependencyState(lock, pkg []byte, modules string) (string, error) {
	state, err := os.ReadFile(filepath.Join(modules, ".package-lock.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return fmt.Sprintf("%x\n%x\n%x\n", sha256.Sum256(lock), sha256.Sum256(pkg), sha256.Sum256(state)), nil
}

func npmCommand(dir string, args ...string) (*exec.Cmd, error) {
	npm, err := exec.LookPath("npm")
	if err != nil {
		return nil, fmt.Errorf("find npm on PATH: %w", err)
	}
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(npm), ".cmd") {
		// The standard Windows npm shim invokes this entry point with Node.
		// Calling it directly avoids cmd.exe expansion of npm arguments.
		args = append([]string{filepath.Join(filepath.Dir(npm), "node_modules", "npm", "bin", "npm-cli.js")}, args...)
		npm, err = exec.LookPath("node")
		if err != nil {
			return nil, fmt.Errorf("find node on PATH: %w", err)
		}
	}
	cmd := exec.Command(npm, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, os.Stderr, os.Stderr
	return cmd, nil
}
