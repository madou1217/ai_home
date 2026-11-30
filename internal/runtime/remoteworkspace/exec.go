// Package remoteworkspace owns agent-host mounts and explicit workspace\n// authority execution. Provider and harness adapters consume these planes.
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
	TargetAWS       Target = "aws"
	TargetMac       Target = "mac" // legacy explicit Mac adapter target
	TargetAuthority Target = "authority"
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

// PrepareMac retains the historical explicit Mac-target adapter.
func PrepareMac(root string, s ExecSpec) (p.RemoteExecStartRequest, error) {
	if s.Target != TargetMac {
		return p.RemoteExecStartRequest{}, errors.New("explicit Mac target required")
	}
	s.Target = TargetAuthority
	return PrepareAuthority(root, s)
}

// PrepareAuthority maps marked absolute mount paths relative to the
// selected authority cwd. No shell string is generated. Local execution
// requests are never silently routed to the authority.
func PrepareAuthority(root string, s ExecSpec) (p.RemoteExecStartRequest, error) {
	var out p.RemoteExecStartRequest
	if s.Target != TargetAuthority || !filepath.IsAbs(root) || s.Executable == "" || strings.ContainsAny(s.Executable, "/\\\x00") {
		return out, errors.New("explicit authority target, absolute mount and executable name required")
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
