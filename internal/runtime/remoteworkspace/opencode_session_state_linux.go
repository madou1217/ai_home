//go:build linux

package remoteworkspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

const openCodeSessionPolicy = "opencode-acp-resume-v3"

type openCodeSessionRecord struct {
	Scope                                                             execOwnerScope
	ControllerID, SessionID, Root, Account, Profile, ConfigDir        string
	Binary, RuntimeDigest, RuntimeVersion, ConfigDigest, PolicyDigest string
	Model, Effort, Mode                                               string
	Turns                                                             uint64
	Dirty                                                             bool
}

type openCodeSessionStore struct {
	owner       *diskExecOwnership
	profile     *os.Root
	lock        *os.File
	profilePath string
	name        string
	record      openCodeSessionRecord
}

func openOpenCodeSessionStore(
	w *NativeWorkspace,
	cfg NativeOpenCodeConfig,
	home, profilePath, configDir, binary, runtimeDigest, runtimeVersion, configDigest string,
) (*openCodeSessionStore, error) {
	if !validLaunchID(cfg.ControllerID) {
		return nil, errors.New("canonical OpenCode controller UUID required")
	}
	owner, ok := w.Terminals().ownership.(*diskExecOwnership)
	if !ok {
		return nil, errors.New("durable execution owner required for OpenCode")
	}
	profile, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	defs, err := json.Marshal(struct {
		Policy, ModelOptionID, EffortOptionID, ModeOptionID, Path, Locale, TempDir, NoProxy string
		ProjectConfigDisabled, ClaudeCodeDisabled, ClaudePromptDisabled, AutoUpdateDisabled bool
		ExactEnvironment, SessionListRequired, SessionResumeRequired, SessionCloseRequired  bool
		PluginsDenied, MCPDenied, PermissionOverridesDenied                                 bool
		HumanACPApproval, AuthorityPTYApproval                                              bool
	}{
		Policy:                    openCodeSessionPolicy,
		ModelOptionID:             "model",
		EffortOptionID:            "effort",
		ModeOptionID:              "mode",
		Path:                      "/usr/bin:/bin",
		Locale:                    "C.UTF-8",
		TempDir:                   filepath.Join(cfg.ExecStateDir, "opencode-tmp"),
		NoProxy:                   "127.0.0.1,localhost,::1",
		ProjectConfigDisabled:     true,
		ClaudeCodeDisabled:        true,
		ClaudePromptDisabled:      true,
		AutoUpdateDisabled:        true,
		ExactEnvironment:          true,
		SessionListRequired:       true,
		SessionResumeRequired:     true,
		SessionCloseRequired:      true,
		PluginsDenied:             true,
		MCPDenied:                 true,
		PermissionOverridesDenied: true,
		HumanACPApproval:          true,
		AuthorityPTYApproval:      true,
	})
	if err != nil {
		_ = profile.Close()
		return nil, err
	}
	policyHash := sha256.Sum256(defs)
	s := &openCodeSessionStore{
		owner:       owner,
		profile:     profile,
		profilePath: home,
		name:        "native-opencode-session-" + cfg.ControllerID + ".json",
		record: openCodeSessionRecord{
			Scope:          owner.scope,
			ControllerID:   cfg.ControllerID,
			Root:           w.Root(),
			Account:        home,
			Profile:        profilePath,
			ConfigDir:      configDir,
			Binary:         binary,
			RuntimeDigest:  runtimeDigest,
			RuntimeVersion: runtimeVersion,
			ConfigDigest:   configDigest,
			PolicyDigest:   hex.EncodeToString(policyHash[:]),
			Model:          cfg.Model,
			Effort:         cfg.Effort,
			Mode:           cfg.Mode,
		},
	}
	fail := func(cause error) (*openCodeSessionStore, error) {
		return nil, errors.Join(cause, s.Close())
	}
	if err = s.checkProfile(); err != nil {
		return fail(err)
	}
	for _, root := range []*os.Root{profile, owner.root} {
		d, openErr := root.Open(".")
		if openErr != nil {
			return fail(openErr)
		}
		var st unix.Stat_t
		var fs unix.Statfs_t
		statErr := errors.Join(
			unix.Fstat(int(d.Fd()), &st),
			unix.Fstatfs(int(d.Fd()), &fs),
			d.Close(),
		)
		if statErr != nil ||
			st.Uid != uint32(os.Geteuid()) ||
			st.Mode&0077 != 0 ||
			fs.Type == unix.FUSE_SUPER_MAGIC ||
			fs.Type == unix.NFS_SUPER_MAGIC ||
			fs.Type == unix.CIFS_SUPER_MAGIC ||
			fs.Type == unix.SMB2_SUPER_MAGIC {
			return fail(errors.New("private local OpenCode profile and checkpoint storage required"))
		}
	}
	s.lock, err = profile.OpenFile(
		"aih-opencode-session.lock",
		os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK,
		0600,
	)
	if err != nil {
		return fail(err)
	}
	if err = checkPrivateOwnerFile(s.lock); err != nil {
		return fail(err)
	}
	if err = unix.Flock(int(s.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fail(errors.New("another persistent OpenCode controller owns this account profile"))
	}
	if cfg.ResumeSession {
		var saved openCodeSessionRecord
		if err = owner.read(s.name, &saved); err != nil {
			return fail(err)
		}
		expected := s.record
		if saved.Scope != expected.Scope ||
			saved.ControllerID != expected.ControllerID ||
			saved.Root != expected.Root ||
			saved.Account != expected.Account ||
			saved.Profile != expected.Profile ||
			saved.ConfigDir != expected.ConfigDir ||
			saved.Binary != expected.Binary ||
			saved.RuntimeDigest != expected.RuntimeDigest ||
			saved.RuntimeVersion != expected.RuntimeVersion ||
			saved.ConfigDigest != expected.ConfigDigest ||
			saved.PolicyDigest != expected.PolicyDigest ||
			saved.Model != expected.Model ||
			saved.Effort != expected.Effort ||
			saved.Mode != expected.Mode ||
			saved.Dirty ||
			saved.Turns == 0 ||
			!validOpenCodeSessionID(saved.SessionID) {
			return fail(errors.New("OpenCode session identity differs or prior turn is unresolved"))
		}
		s.record = saved
		saved.Dirty = true
		if err = s.save(saved, false); err != nil {
			return fail(err)
		}
	} else {
		initial := s.record
		initial.Dirty = true
		if err = s.save(initial, true); err != nil {
			return fail(err)
		}
	}
	return s, nil
}

func validOpenCodeSessionID(id string) bool {
	if id == "" || len(id) > 128 || strings.TrimSpace(id) != id ||
		strings.ContainsAny(id, "\x00\r\n/\\") {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func (s *openCodeSessionStore) checkProfile() error {
	opened, err := s.profile.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Lstat(s.profilePath)
	if err != nil || !current.IsDir() || current.Mode().Perm()&0077 != 0 || !os.SameFile(opened, current) {
		return errors.New("OpenCode account profile identity or privacy changed")
	}
	return nil
}

func (s *openCodeSessionStore) save(record openCodeSessionRecord, initial bool) error {
	if err := s.checkProfile(); err != nil {
		return err
	}
	name := s.name
	if !initial {
		name = ".opencode-session-" + uuid.NewString() + ".pending"
	}
	if err := s.owner.publish(name, record); err != nil {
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
	s.record = record
	return nil
}
func (s *openCodeSessionStore) Close() error {
	var lockErr error
	if s.lock != nil {
		lockErr = s.lock.Close()
	}
	var profileErr error
	if s.profile != nil {
		profileErr = s.profile.Close()
	}
	return errors.Join(lockErr, profileErr)
}

func (s *openCodeSessionStore) commitNew(sessionID string) error {
	if !validOpenCodeSessionID(sessionID) || !s.record.Dirty || s.record.SessionID != "" || s.record.Turns != 0 {
		return errors.New("invalid new OpenCode session checkpoint")
	}
	record := s.record
	record.SessionID = sessionID
	record.Dirty = false
	return s.save(record, false)
}

func (s *openCodeSessionStore) confirmResume(sessionID string) error {
	if !s.record.Dirty || !validOpenCodeSessionID(sessionID) ||
		s.record.SessionID != sessionID || s.record.Turns == 0 {
		return errors.New("OpenCode resumed session identity differs")
	}
	record := s.record
	record.Dirty = false
	return s.save(record, false)
}

func (s *openCodeSessionStore) begin() error {
	if s.record.Dirty || !validOpenCodeSessionID(s.record.SessionID) || s.record.Turns == ^uint64(0) {
		return errors.New("OpenCode session is unresolved")
	}
	if err := s.checkProfile(); err != nil {
		return err
	}
	record := s.record
	record.Dirty = true
	return s.save(record, false)
}

func (s *openCodeSessionStore) settle() error {
	if !s.record.Dirty || !validOpenCodeSessionID(s.record.SessionID) || s.record.Turns == ^uint64(0) {
		return errors.New("OpenCode turn was not durably admitted")
	}
	record := s.record
	record.Turns++
	record.Dirty = false
	return s.save(record, false)
}

func (s *openCodeSessionStore) markDirty() error {
	if s == nil || s.record.ControllerID == "" {
		return nil
	}
	if s.record.Dirty {
		return nil
	}
	record := s.record
	record.Dirty = true
	return s.save(record, false)
}

// openCodeRuntimeDigest binds a persistent session to the exact audited CLI
// binary. A replaced executable requires a new controller rather than silently
// resuming a session under different runtime code.
func openCodeRuntimeDigest(binary string) (string, error) {
	fd, err := unix.Open(binary, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	file := os.NewFile(uintptr(fd), binary)
	defer file.Close()
	var st unix.Stat_t
	var fs unix.Statfs_t
	if err = unix.Fstat(fd, &st); err != nil {
		return "", err
	}
	if err = unix.Fstatfs(fd, &fs); err != nil {
		return "", err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size <= 0 || st.Size > 512*1024*1024 ||
		st.Mode&0022 != 0 || st.Mode&0111 == 0 || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) ||
		fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC ||
		fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
		return "", errors.New("missing or unsafe OpenCode executable")
	}
	real, err := filepath.EvalSymlinks(binary)
	if err != nil || real != binary {
		return "", errors.New("non-canonical OpenCode executable")
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, io.LimitReader(file, 512*1024*1024+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
