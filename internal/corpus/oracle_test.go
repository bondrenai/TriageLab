package corpus

// The oracle check runs each case's oracle steps and requires the evidence
// the manifest expects, so every published expectation is an observed result
// rather than design intent. It is the one corpus test that executes fixture
// code. The authored cases are first-party fixtures and run like
// casefile.TestDeterministicFixture, on this host's python3. The upstream
// real-issue cases are third-party code: they run only on request, with
// TRIAGELAB_CORPUS_ORACLE=1, or inside the sandbox. With
// TRIAGELAB_CORPUS_IMAGE set to "default" or a digest-pinned image reference,
// every step runs in that image through Docker without a network, which
// checks the corpus against the real sandbox runtime. Nothing here contacts
// kagent, a model, or a sandbox, so nothing here is evidence about them.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bondrenai/TriageLab/internal/agent"
)

// oracleTimeout matches the default investigation process timeout.
const oracleTimeout = 60 * time.Second

// oracleTarget is where a step runs: this host's python3, or python3 inside a
// digest-pinned sandbox image. examples is the corpus root, mounted read-only
// in the image so {case:name} references resolve.
type oracleTarget struct {
	python   string
	image    string
	examples string
}

func TestOracleReproducesExpectations(t *testing.T) {
	if os.Getenv("TRIAGELAB_CORPUS_ORACLE") == "0" {
		t.Skip("TRIAGELAB_CORPUS_ORACLE=0 skips the corpus fixtures")
	}
	// An explicit run must check everything it was asked to: whatever is
	// missing fails it instead of being skipped.
	explicit := os.Getenv("TRIAGELAB_CORPUS_ORACLE") == "1" || os.Getenv("TRIAGELAB_CORPUS_IMAGE") != ""
	unavailable := t.Skipf
	if explicit {
		unavailable = t.Fatalf
	}
	loaded := loadTestCorpus(t)
	target := oracleTarget{examples: filepath.Dir(loaded.Paths[0])}
	if reference := os.Getenv("TRIAGELAB_CORPUS_IMAGE"); reference != "" {
		image, err := sandboxImage(reference)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := exec.LookPath("docker"); err != nil {
			t.Fatalf("TRIAGELAB_CORPUS_IMAGE needs docker on PATH: %v", err)
		}
		target.image = image
		t.Logf("running inside %s", image)
	}
	if target.image == "" {
		python, err := exec.LookPath("python3")
		if err != nil {
			unavailable("the oracle check needs python3 on PATH, or TRIAGELAB_CORPUS_IMAGE")
		}
		target.python = python
		version, err := exec.Command(python, "-c", "import sys; print('%d.%d.%d' % sys.version_info[:3])").Output()
		if err != nil {
			t.Fatalf("python3 version: %v", err)
		}
		var major, minor int
		if _, err := fmt.Sscanf(strings.TrimSpace(string(version)), "%d.%d", &major, &minor); err != nil || major != 3 || minor < 11 {
			unavailable("the oracle check needs Python 3.11 or newer, the first release with the sandbox's string hashing; found %q", strings.TrimSpace(string(version)))
		}
		t.Logf("running with python3 %s at %s; this is not the sandbox image", strings.TrimSpace(string(version)), python)
	}
	directories := map[string]string{}
	for _, entry := range loaded.Cases {
		directories[entry.Name] = entry.Dir
	}
	for _, entry := range loaded.Cases {
		ready, problems, err := entry.CheckedOut()
		if err != nil {
			t.Errorf("%s: %v", entry.Name, err)
			continue
		}
		if !ready {
			report := t.Logf
			if explicit {
				report = t.Errorf
			}
			report("%s: not run, %s; run make corpus-checkout", entry.Name, strings.Join(problems, ", "))
			continue
		}
		// Third-party code runs only on request or inside the sandbox.
		if entry.Source != nil && !explicit {
			t.Logf("%s: skipped; upstream cases run with TRIAGELAB_CORPUS_ORACLE=1 or a sandbox image", entry.Name)
			continue
		}
		// A step may run another case's snapshot, such as the fix of a
		// real issue; that case has to be checked out too.
		checkedOut := func(name string) bool {
			for _, other := range loaded.Cases {
				if other.Name == name {
					ok, _, _ := other.CheckedOut()
					return ok
				}
			}
			return false
		}
		t.Run(entry.Name, func(t *testing.T) {
			for _, step := range entry.Oracle {
				referenced := false
				for _, reference := range caseReference.FindAllStringSubmatch(strings.Join(step.Command, " "), -1) {
					if !checkedOut(reference[1]) {
						t.Logf("%s: not run, it runs case %s, which is not checked out; run make corpus-checkout", step.Label, reference[1])
						referenced = true
					}
				}
				if referenced {
					continue
				}
				// A step that pins the hash seed models a deployment that
				// does; every other step must not depend on it.
				seeds := []string{"0", "1"}
				if pinned := step.Env["PYTHONHASHSEED"]; pinned != "" {
					seeds = []string{pinned}
				}
				for _, seed := range seeds {
					dir := scratchCopy(t, entry.Dir)
					for _, from := range step.Copy {
						data, err := os.ReadFile(filepath.Join(filepath.Dir(entry.Dir), from))
						if err != nil {
							t.Fatalf("copy %s: %v", from, err)
						}
						if err := os.WriteFile(filepath.Join(dir, filepath.Base(from)), data, 0o644); err != nil {
							t.Fatal(err)
						}
					}
					args := make([]string, len(step.Command))
					for i, argument := range step.Command {
						args[i] = caseReference.ReplaceAllStringFunc(argument, func(reference string) string {
							name := caseReference.FindStringSubmatch(reference)[1]
							if target.image != "" {
								relative, err := filepath.Rel(target.examples, directories[name])
								if err != nil {
									t.Fatal(err)
								}
								return "/corpus/" + filepath.ToSlash(relative)
							}
							return directories[name]
						})
					}
					experiment, output, err := target.run(dir, step.Env, seed, args[1:]...)
					if err != nil {
						t.Errorf("%s: %v\n%s", step.Label, err, output)
						continue
					}
					if !step.Matches(experiment) {
						t.Errorf("%s: PYTHONHASHSEED=%s did not produce exit %s with %q and without %q\ncommand: python3 %s\nexit %d\n%s",
							step.Label, seed, step.Exit, step.OutputContains, step.OutputNotContains, strings.Join(args[1:], " "), int(experiment["exit_code"].(float64)), output)
					}
				}
			}
		})
	}
}

// sandboxImage resolves "default" to the workload image the installation
// manifest pins, and accepts any other digest-pinned reference unchanged.
func sandboxImage(reference string) (string, error) {
	if reference != "default" {
		if !strings.Contains(reference, "@sha256:") {
			return "", fmt.Errorf("TRIAGELAB_CORPUS_IMAGE must be default or an image pinned by digest")
		}
		return reference, nil
	}
	rendered, err := agent.Manifest("", "", "")
	if err != nil {
		return "", err
	}
	var list struct {
		Items []struct {
			Kind string `json:"kind"`
			Spec struct {
				Workload struct {
					Image string `json:"image"`
				} `json:"workload"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rendered, &list); err != nil {
		return "", err
	}
	for _, item := range list.Items {
		if item.Kind == "SandboxTemplate" && strings.Contains(item.Spec.Workload.Image, "@sha256:") {
			return item.Spec.Workload.Image, nil
		}
	}
	return "", fmt.Errorf("the installation manifest pins no digest-pinned workload image")
}

// run executes one oracle command without a shell, in a scratch copy of the
// case directory, with the sandbox image's locale and no inherited
// environment beyond PATH. It returns the result as a collected experiment.
func (target oracleTarget) run(dir string, settings map[string]string, seed string, args ...string) (map[string]any, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), oracleTimeout)
	defer cancel()
	var cmd *exec.Cmd
	if target.image != "" {
		docker := []string{"run", "--rm", "--network", "none",
			"--mount", "type=bind,source=" + dir + ",target=/data/workspace",
			"--mount", "type=bind,source=" + target.examples + ",target=/corpus,readonly",
			"--workdir", "/data/workspace", "--env", "PYTHONDONTWRITEBYTECODE=1", "--env", "PYTHONHASHSEED=" + seed}
		for name, value := range settings {
			docker = append(docker, "--env", name+"="+value)
		}
		cmd = exec.CommandContext(ctx, "docker", append(append(docker, target.image, "python3"), args...)...)
	} else {
		cmd = exec.CommandContext(ctx, target.python, args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "LANG=C.UTF-8", "LC_CTYPE=C.UTF-8", "PYTHONDONTWRITEBYTECODE=1", "PYTHONHASHSEED=" + seed}
		for name, value := range settings {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	output := "stdout:\n" + stdout.String() + "stderr:\n" + stderr.String()
	if ctx.Err() != nil {
		return nil, output, fmt.Errorf("exceeded %s", oracleTimeout)
	}
	if err != nil && code < 0 {
		return nil, output, err
	}
	// The result takes the same JSON form as a collected experiment in a saved
	// report, which is what the matchers read.
	experiment, err := Canonical(map[string]any{
		"process_id": "oracle", "command": append([]string{"python3"}, args...), "state": "PROCESS_STATE_EXITED",
		"exit_code": code, "stdout": stdout.String(), "stderr": stderr.String(), "truncated": false,
	})
	if err != nil {
		return nil, output, err
	}
	return experiment, output, nil
}

// scratchCopy copies the regular files of a case directory, as intake would,
// and refuses anything intake would refuse.
func scratchCopy(t *testing.T, dir string) string {
	t.Helper()
	target, err := os.MkdirTemp("", "triagelab-corpus-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(target) })
	err = filepath.WalkDir(dir, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "__pycache__" && name != dir {
				return fs.SkipDir
			}
			return os.MkdirAll(filepath.Join(target, relative), 0o755)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", relative)
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(target, relative), data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy %s: %v", dir, err)
	}
	// Docker must see a real path: macOS temp directories are links.
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		return resolved
	}
	return target
}
