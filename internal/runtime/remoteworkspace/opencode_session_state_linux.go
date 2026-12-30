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

const openCodeSessionPolicy = "opencode-acp-resume-authority-http-v4"
const openCodeAuthorityActive = "aih-opencode-authority-active-v1.json"
const openCodeJournalGuard = "native-opencode-authority-active-v1.json"

type openCodeSessionRecord struct {
	Scope                                                             execOwnerScope
	ControllerID, SessionID, Root, Account, Profile, ConfigDir        string
	Binary, RuntimeDigest, RuntimeVersion, ConfigDigest, PolicyDigest string
	Model, Effort, Mode                                               string
	PolicyVersion, AuthoritySchema, AuthorityTransport, OverlayDigest string
	Turns                                                             uint64
	Dirty                                                             bool
	Closed                                                            bool
}

type openCodeSessionStore struct {
	owner           *diskExecOwnership
	profile         *os.Root
	lock            *os.File
	profilePath     string
	name            string
	record          openCodeSessionRecord
	persistent      bool
	rootLease       *os.Root
	rootPath        string
	activeMarker    *os.File
	journalGuard    *os.File
	markerPublished bool
}

func openOpenCodeSessionStore(
	w *NativeWorkspace,
	cfg NativeOpenCodeConfig,
	home, profilePath, configDir, binary, runtimeDigest, runtimeVersion, configDigest string,
) (*openCodeSessionStore, error) {
	if cfg.ControllerID != "" && !validLaunchID(cfg.ControllerID) {
		return nil, errors.New("canonical OpenCode controller UUID required")
	}
	owner, ok := w.Terminals().ownership.(*diskExecOwnership)
	if !ok || owner == nil || owner.root == nil || owner.lock == nil || owner.scope.Version != 1 || owner.scope.Workspace != w.ID() || owner.scope.Connector == "" || owner.scope.RootIdentity == "" || !validLaunchID(owner.scope.Journal) {
		return nil, errors.New("durable bound execution owner required for OpenCode")
	}
	profile, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	overlay, err := openCodeAuthorityConfig(w.Root())
	if err != nil {
		_ = profile.Close()
		return nil, err
	}
	overlayHash := sha256.Sum256([]byte(overlay))
	defs, err := json.Marshal(struct {
		Policy, ModelOptionID, EffortOptionID, ModeOptionID, Path, Locale, TempDir, NoProxy string
		AuthorityPolicy, AuthoritySchema, AuthorityTransport, OverlayDigest                 string
		ProjectConfigDisabled, ClaudeCodeDisabled, ClaudePromptDisabled, AutoUpdateDisabled bool
		ExactEnvironment, SessionListRequired, SessionResumeRequired, SessionCloseRequired  bool
		PluginsDenied, AmbientMCPDenied, PermissionOverridesDenied                          bool
		HumanACPApproval, AuthorityPTYApproval                                              bool
	}{
		Policy:                    openCodeSessionPolicy,
		AuthorityPolicy:           openCodeAuthorityPolicy,
		AuthoritySchema:           openCodeExecSchema,
		AuthorityTransport:        openCodeMCPTransportPolicy,
		OverlayDigest:             hex.EncodeToString(overlayHash[:]),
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
		SessionListRequired:       cfg.ControllerID != "",
		SessionResumeRequired:     cfg.ControllerID != "",
		SessionCloseRequired:      true,
		PluginsDenied:             true,
		AmbientMCPDenied:          true,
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
		persistent:  cfg.ControllerID != "",
		rootPath:    w.Root(),
		profile:     profile,
		profilePath: home,
		name:        "native-opencode-session-" + cfg.ControllerID + ".json",
		record: openCodeSessionRecord{
			Scope:              owner.scope,
			ControllerID:       cfg.ControllerID,
			Root:               w.Root(),
			Account:            home,
			Profile:            profilePath,
			ConfigDir:          configDir,
			Binary:             binary,
			RuntimeDigest:      runtimeDigest,
			RuntimeVersion:     runtimeVersion,
			ConfigDigest:       configDigest,
			PolicyDigest:       hex.EncodeToString(policyHash[:]),
			Model:              cfg.Model,
			Effort:             cfg.Effort,
			Mode:               cfg.Mode,
			PolicyVersion:      openCodeSessionPolicy,
			AuthoritySchema:    openCodeAuthorityPolicy + ":" + openCodeAuthorityAction,
			AuthorityTransport: openCodeMCPTransportPolicy,
			OverlayDigest:      hex.EncodeToString(overlayHash[:]),
		},
	}
	fail := func(cause error) (*openCodeSessionStore, error) {
		return nil, errors.Join(cause, s.Close())
	}
	s.rootLease, err = os.OpenRoot(w.Root())
	if err != nil {
		return fail(err)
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
		return fail(errors.New("another OpenCode controller owns this account profile"))
	}
	if _, activeErr := profile.Lstat(openCodeAuthorityActive); !errors.Is(activeErr, os.ErrNotExist) {
		return fail(errors.New("prior OpenCode authority generation is active or UNKNOWN; preserve for operator"))
	}
	if _, guardErr := owner.root.Lstat(openCodeJournalGuard); !errors.Is(guardErr, os.ErrNotExist) {
		return fail(errors.New("prior OpenCode authority journal generation is active or UNKNOWN; preserve for operator"))
	}
	if !s.persistent {
		if err = s.publishActive(); err != nil {
			return fail(err)
		}
		return s, nil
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
			saved.PolicyVersion != expected.PolicyVersion ||
			saved.AuthoritySchema != expected.AuthoritySchema ||
			saved.AuthorityTransport != expected.AuthorityTransport ||
			saved.OverlayDigest != expected.OverlayDigest ||
			saved.Model != expected.Model ||
			saved.Effort != expected.Effort ||
			saved.Mode != expected.Mode ||
			saved.Dirty ||
			!saved.Closed ||
			saved.Turns == 0 ||
			!validOpenCodeSessionID(saved.SessionID) {
			return fail(errors.New("OpenCode session policy/identity differs or prior turn is unresolved; old records require a new controller, never automatic migration"))
		}
		s.record = saved
		saved.Dirty = true
		saved.Closed = false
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
	if err = s.publishActive(); err != nil {
		return fail(err)
	}
	return s, nil
}

// A partial or stale marker is never overwritten or removed on startup.
// The journal guard is shared across profiles/controllers, including ephemeral
// sessions, and is durable before the profile marker or any listener/ACP start.
// Only a proven local Close removes the exact inodes this generation published.
func (s *openCodeSessionStore) publishActive() error {
	body, err := json.Marshal(struct {
		Policy, Generation, Controller, Runtime, Account, Profile string
		Scope                                                     execOwnerScope
	}{openCodeSessionPolicy, uuid.NewString(), s.record.ControllerID, s.record.RuntimeDigest, s.record.Account, s.record.Profile, s.owner.scope})
	if err != nil {
		return err
	}
	for _, target := range []struct {
		root *os.Root
		name string
		file **os.File
	}{
		{s.owner.root, openCodeJournalGuard, &s.journalGuard},
		{s.profile, openCodeAuthorityActive, &s.activeMarker},
	} {
		f, err := target.root.OpenFile(target.name, os.O_CREATE|os.O_EXCL|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
		if err != nil {
			return errors.New("OpenCode authority generation remains active or UNKNOWN; preserve for operator")
		}
		*target.file = f
		if err = checkPrivateOwnerFile(f); err != nil {
			return err
		}
		info, err := f.Stat()
		if err != nil || info.Mode().Perm() != 0600 {
			return errors.New("OpenCode authority generation requires a private 0600 marker")
		}
		n, err := f.Write(body)
		if err == nil && n != len(body) {
			err = io.ErrShortWrite
		}
		dir, openErr := target.root.Open(".")
		if openErr != nil {
			return errors.Join(err, f.Sync(), openErr)
		}
		if err = errors.Join(err, f.Sync(), dir.Sync(), dir.Close()); err != nil {
			return err
		}
	}
	s.markerPublished = true
	return nil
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

func (s *openCodeSessionStore) checkJournalGuard() error {
	if s.journalGuard == nil {
		return errors.New("OpenCode authority journal generation guard unavailable")
	}
	if err := checkPrivateOwnerFile(s.journalGuard); err != nil {
		return err
	}
	opened, openErr := s.journalGuard.Stat()
	current, currentErr := s.owner.root.Lstat(openCodeJournalGuard)
	if openErr != nil || currentErr != nil || !current.Mode().IsRegular() || current.Mode().Perm() != 0600 || !os.SameFile(opened, current) {
		return errors.New("OpenCode authority journal generation guard identity changed")
	}
	return nil
}

func (s *openCodeSessionStore) checkProfile() error {
	if s.journalGuard != nil {
		if err := s.checkJournalGuard(); err != nil {
			return err
		}
	}
	if s.activeMarker != nil {
		opened, openErr := s.activeMarker.Stat()
		current, currentErr := s.profile.Lstat(openCodeAuthorityActive)
		if openErr != nil || currentErr != nil || !current.Mode().IsRegular() || current.Mode().Perm() != 0600 || !os.SameFile(opened, current) {
			return errors.New("OpenCode authority generation marker identity changed")
		}
	}
	if s.rootLease == nil {
		return errors.New("OpenCode root lease unavailable")
	}
	leased, leaseErr := s.rootLease.Stat(".")
	currentRoot, rootErr := os.Lstat(s.rootPath)
	if leaseErr != nil || rootErr != nil || !currentRoot.IsDir() || currentRoot.Mode()&os.ModeSymlink != 0 || !os.SameFile(leased, currentRoot) {
		return errors.New("OpenCode mounted root identity changed")
	}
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
	if !s.persistent {
		s.record = record
		return nil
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
	// This method is invoked only before dispatch, or after the caller proved
	// handler/callback drain, original agent wait and remote job settlement.
	if s.markerPublished {
		if err := s.checkProfile(); err != nil {
			return err
		}
		if err := s.profile.Remove(openCodeAuthorityActive); err != nil {
			return err
		}
		dir, err := s.profile.Open(".")
		if err != nil {
			return err
		}
		if err = errors.Join(dir.Sync(), dir.Close()); err != nil {
			return err
		}
		// Retire the shared journal guard last. Any partial/profile cleanup
		// failure above leaves it durable even for another home/controller.
		if err := s.checkJournalGuard(); err != nil {
			return err
		}
		if err := s.owner.root.Remove(openCodeJournalGuard); err != nil {
			return err
		}
		if err := s.owner.sync(); err != nil {
			return err
		}
		s.markerPublished = false
	}
	var profileErr, rootErr, markerErr, guardErr error
	if s.activeMarker != nil {
		markerErr = s.activeMarker.Close()
	}
	if s.journalGuard != nil {
		guardErr = s.journalGuard.Close()
	}
	if s.profile != nil {
		profileErr = s.profile.Close()
	}
	if s.rootLease != nil {
		rootErr = s.rootLease.Close()
	}
	if err := errors.Join(profileErr, rootErr, markerErr, guardErr); err != nil {
		return err
	}
	// Release exclusivity last. Unpublished/partial markers remain fail-closed
	// in their journal/profile even after process exit drops the kernel locks.
	if s.lock != nil {
		return s.lock.Close()
	}
	return nil
}

func (s *openCodeSessionStore) markClosed() error {
	if !validOpenCodeSessionID(s.record.SessionID) {
		return errors.New("unbound OpenCode session cannot be marked closed")
	}
	record := s.record
	record.Closed = true
	return s.save(record, false)
}

func (s *openCodeSessionStore) commitNew(sessionID string) error {
	if !validOpenCodeSessionID(sessionID) || (s.persistent && !s.record.Dirty) || s.record.SessionID != "" || s.record.Turns != 0 {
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
	if s.record.Dirty || s.record.Closed || !validOpenCodeSessionID(s.record.SessionID) || s.record.Turns == ^uint64(0) {
		return errors.New("OpenCode session is unresolved")
	}
	if err := s.checkProfile(); err != nil {
		return err
	}
	if err := validateOpenCodeAuthoritySources(s.record.Account, s.record.ConfigDir); err != nil {
		return err
	}
	if err := validateNoProjectOpenCodeConfig(s.record.Root); err != nil {
		return err
	}
	digest, err := openCodeConfigDigest(s.record.ConfigDir)
	if err != nil || digest != s.record.ConfigDigest {
		return errors.New("OpenCode private configuration changed")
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
	if s == nil {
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
