//go:build linux

package remoteworkspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

const dshSessionPolicy = "dsh-acp-resume-v1"

type dshSessionRecord struct {
	Scope                                                    execOwnerScope
	ControllerID, SessionID, Root, Account, Profile          string
	Node, Entry, Model, Effort, PackageVersion, RuntimeDigest, PolicyDigest string
	Turns                                                    uint64
	Dirty                                                    bool
}

type dshSessionStore struct {
	owner             *diskExecOwnership
	profile           *os.Root
	lock              *os.File
	profilePath, name string
	record            dshSessionRecord
}

func openDSHSessionStore(w *NativeWorkspace, c NativeDSHConfig, home, node, entry string) (*dshSessionStore, error) {
	if !validLaunchID(c.SessionID) {
		return nil, errors.New("canonical DSH controller UUID required")
	}
	owner, ok := w.Terminals().ownership.(*diskExecOwnership)
	if !ok {
		return nil, errors.New("durable execution owner required for DSH")
	}
	profilePath:=filepath.Join(home,".dsh")
	runtimeDigest,err:=dshRuntimeDigest(entry)
	if err!=nil{return nil,err}
	profile,err:=os.OpenRoot(profilePath)
	if err != nil {
		return nil, err
	}
	defs, err := json.Marshal(struct {
		Policy string
		Plugin string
		Tools  any
	}{dshSessionPolicy, codexDigest(dshAuthorityPlugin), codexDynamicTools()})
	if err != nil {
		profile.Close()
		return nil, err
	}
	s := &dshSessionStore{owner: owner, profile: profile, profilePath: profilePath, name: "native-dsh-session-" + c.SessionID + ".json", record: dshSessionRecord{
		Scope: owner.scope, ControllerID: c.SessionID, Root: w.Root(), Account: home, Profile: profilePath,
		Node: node, Entry: entry, Model: c.Model, Effort: c.Effort, PackageVersion:supportedDSHVersion,RuntimeDigest:runtimeDigest,
		PolicyDigest: codexDigest(defs),
	}}
	fail := func(e error) (*dshSessionStore, error) { return nil, errors.Join(e, s.Close()) }
	if err = s.checkProfile(); err != nil {
		return fail(err)
	}
	for _, root := range []*os.Root{profile, owner.root} {
		d, err := root.Open(".")
		if err != nil {
			return fail(err)
		}
		var st unix.Stat_t
		var fs unix.Statfs_t
		err = errors.Join(unix.Fstat(int(d.Fd()), &st), unix.Fstatfs(int(d.Fd()), &fs), d.Close())
		if err != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 || fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC || fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
			return fail(errors.New("private local DSH profile and checkpoint storage required"))
		}
	}
	s.lock, err = profile.OpenFile("aih-native-session.lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return fail(err)
	}
	if err = checkPrivateOwnerFile(s.lock); err != nil {
		return fail(err)
	}
	if err = unix.Flock(int(s.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fail(errors.New("another persistent DSH controller owns this profile"))
	}
	if c.ResumeSession {
		var r dshSessionRecord
		if err = owner.read(s.name, &r); err != nil {
			return fail(err)
		}
		x := s.record
		if r.Scope != x.Scope || r.ControllerID != x.ControllerID || r.Root != x.Root || r.Account != x.Account || r.Profile != x.Profile || r.Node != x.Node || r.Entry != x.Entry || r.Model!=x.Model||r.Effort!=x.Effort||r.PackageVersion!=x.PackageVersion||r.RuntimeDigest!=x.RuntimeDigest||r.PolicyDigest!=x.PolicyDigest || r.Dirty || r.Turns == 0 || !validDSHSessionID(r.SessionID) {
			return fail(errors.New("DSH session identity differs or prior turn unresolved"))
		}
		s.record = r
		r.Dirty = true
		if err = s.save(r, false); err != nil {
			return fail(err)
		}
	} else {
		r := s.record
		r.Dirty = true
		if err = s.save(r, true); err != nil {
			return fail(err)
		}
	}
	return s, nil
}
func validDSHSessionID(id string) bool {
	if id == "" || len(id) > 128 || strings.TrimSpace(id) != id || strings.ContainsAny(id, "\x00\r\n/\\") {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
func (s *dshSessionStore) checkProfile() error {
	a, err := s.profile.Stat(".")
	if err != nil {
		return err
	}
	b, err := os.Lstat(s.profilePath)
	if err != nil || !b.IsDir() || b.Mode().Perm()&0077 != 0 || !os.SameFile(a, b) {
		return errors.New("DSH profile identity or privacy changed")
	}
	return nil
}
func (s *dshSessionStore) save(r dshSessionRecord, initial bool) error {
	if err := s.checkProfile(); err != nil {
		return err
	}
	name := s.name
	if !initial {
		name = ".dsh-session-" + uuid.NewString() + ".pending"
	}
	if err := s.owner.publish(name, r); err != nil {
		return err
	}
	if !initial {
		if err := s.owner.root.Rename(name, s.name); err != nil {
			return err
		}
		if err := s.owner.sync(); err != nil {
			return err
		}
	}
	s.record = r
	return nil
}
func (s *dshSessionStore) Close() error {
	var err error
	if s.lock != nil {
		err = s.lock.Close()
	}
	return errors.Join(err, s.profile.Close())
}
func (s *dshSessionStore) commitNew(sessionID string) error {
	if !validDSHSessionID(sessionID) || !s.record.Dirty || s.record.SessionID != "" || s.record.Turns != 0 {
		return errors.New("invalid new DSH session checkpoint")
	}
	r := s.record
	r.SessionID = sessionID
	r.Dirty = false
	return s.save(r, false)
}
func (s *dshSessionStore) confirmResume(sessionID string) error {
	if !s.record.Dirty || !validDSHSessionID(sessionID) || s.record.SessionID != sessionID || s.record.Turns == 0 {
		return errors.New("DSH resumed session identity differs")
	}
	r := s.record
	r.Dirty = false
	return s.save(r, false)
}
func (s *dshSessionStore) begin() error {
	if s.record.Dirty || !validDSHSessionID(s.record.SessionID) || s.record.Turns == ^uint64(0) {
		return errors.New("DSH session is unresolved")
	}
	if err := s.checkProfile(); err != nil {
		return err
	}
	r := s.record
	r.Dirty = true
	return s.save(r, false)
}
func (s *dshSessionStore) settle() error {
	if !s.record.Dirty || !validDSHSessionID(s.record.SessionID) || s.record.Turns == ^uint64(0) {
		return errors.New("DSH turn was not durably admitted")
	}
	r := s.record
	r.Turns++
	r.Dirty = false
	return s.save(r, false)
}

// dshRuntimeDigest binds the session to the installed ACP runtime, not only
// the top-level CLI version. A replaced ACP app/bridge or core tool runner
// must be explicitly migrated rather than silently resumed.
func dshRuntimeDigest(entry string) (string, error) {
	root := filepath.Dir(filepath.Dir(entry))
	var hoistedNodeModules string
	if filepath.Base(filepath.Dir(root)) == "@deepseek-ai" && filepath.Base(filepath.Dir(filepath.Dir(root))) == "node_modules" {
		hoistedNodeModules = filepath.Dir(filepath.Dir(root))
	}
	files := []string{
		"package.json", "lib/bin.js",
		"node_modules/@deepseek-ai/dsh-acp-app/package.json",
		"node_modules/@deepseek-ai/dsh-acp-app/lib/index.js",
		"node_modules/@deepseek-ai/dsh-acp/package.json",
		"node_modules/@deepseek-ai/dsh-acp/lib/index.js",
		"node_modules/@deepseek-ai/dsh-base/package.json",
		"node_modules/@deepseek-ai/dsh-base/lib/index.js",
		"node_modules/@deepseek-ai/dsh-cordis-client-runner/package.json",
		"node_modules/@deepseek-ai/dsh-cordis-client-runner/lib/client.js",
	}
	h := sha256.New()
	for _, name := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) && hoistedNodeModules != "" && strings.HasPrefix(name, "node_modules/") {
			hoistedPath := filepath.Join(hoistedNodeModules, filepath.FromSlash(strings.TrimPrefix(name, "node_modules/")))
			if hInfo, hErr := os.Lstat(hoistedPath); hErr == nil {
				path, info, err = hoistedPath, hInfo, nil
			}
		}
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > 16*1024*1024 {
			return "", errors.New("missing or unsafe DSH runtime component: " + name)
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) {
			return "", errors.New("untrusted DSH runtime component owner: " + name)
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil || real != path {
			return "", errors.New("non-canonical DSH runtime component: " + name)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
