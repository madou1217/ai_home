package workspaceconnector

// wslPTYConfig is the authenticated, per-connector authority context used to
// create an isolated WSL terminal. The actual FUSE mount root is per session.
type wslPTYConfig struct {
	Distribution      string
	StateRoot         string
	WorkspaceRoot     string
	DrvFSRoot         string
	WorkspaceID       string
	WindowsRoot       string
	WindowsState      string
	StateDirLinux     string
	AuthorityIdentity string
}
