// Package remoteworkspace contains target-aware orchestration for the native
// AWS agent and its explicitly remote Mac command plane.
package remoteworkspace

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type Target string

const (
	TargetAWS Target = "aws"
	TargetMac Target = "mac"
)

// ExecSpec requires the execution target, mounted cwd, and explicit path
// arguments. It never guesses which arbitrary strings are paths.
type ExecSpec struct {
	Target     Target
	Cwd        string
	Executable string
	Args       []string
	PathArgs   []int
	TimeoutMS  int
}

func relative(root, name string) (string, error) {
	if !filepath.IsAbs(name) {
		return "", errors.New("mounted path must be absolute")
	}
	rel, err := filepath.Rel(root, filepath.Clean(name))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path is outside remote mount")
	}
	rel = filepath.ToSlash(rel)
	if !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\\x00") {
		return "", errors.New("invalid workspace path")
	}
	return rel, nil
}

// PrepareMac converts only marked absolute mount paths to paths relative to
// the chosen Mac cwd. All other argv strings remain literal. No shell string
// is generated, and a request for AWS execution cannot silently run on Mac.
func PrepareMac(root string, s ExecSpec) (p.RemoteExecStartRequest, error) {
	var out p.RemoteExecStartRequest
	if s.Target != TargetMac || !filepath.IsAbs(root) || s.Executable == "" || strings.ContainsAny(s.Executable, "/\\\x00") {
		return out, errors.New("explicit Mac target, absolute mount and executable name required")
	}
	root = filepath.Clean(root)
	cwd, err := relative(root, s.Cwd)
	if err != nil {
		return out, err
	}
	args := append([]string{}, s.Args...)
	marked := make(map[int]bool)
	for _, i := range s.PathArgs {
		if i < 0 || i >= len(args) || marked[i] {
			return out, errors.New("invalid or repeated path argument index")
		}
		marked[i] = true
		rel, err := relative(root, args[i])
		if err != nil {
			return out, err
		}
		mapped, err := filepath.Rel(filepath.FromSlash(cwd), filepath.FromSlash(rel))
		if err != nil {
			return out, err
		}
		args[i] = filepath.ToSlash(mapped)
	}
	for i, a := range args {
		if strings.ContainsRune(a, 0) {
			return out, errors.New("invalid argv")
		}
		if !marked[i] && filepath.IsAbs(a) {
			return out, errors.New("absolute argv path requires explicit mapping")
		}
	}
	return p.RemoteExecStartRequest{ID: uuid.NewString(), Executable: s.Executable, Args: args, Cwd: cwd, TimeoutMS: s.TimeoutMS}, nil
}
