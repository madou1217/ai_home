package remoteconnector

// Mutation contracts are authority-local until the writable mount and
// separately negotiated grant are implemented. They are not V1 RPC operations.
const (
	MutationCreate   = "create"
	MutationMkdir    = "mkdir"
	MutationWrite    = "write"
	MutationTruncate = "truncate"
	MutationRename   = "rename"
	MutationUnlink   = "unlink"
	MutationRmdir    = "rmdir"
	MutationFsync    = "fsync"
	MutationAppend   = "append"
	MutationChmod    = "chmod"
	// MutationPrivateACL is a Windows-only, owner-checked DACL tightening
	// operation; it is not an arbitrary ACL editor or POSIX chmod substitute.
	MutationPrivateACL        = "private-acl"
	MutationTimes             = "times"
	MutationSymlink           = "symlink"
	MaxMutationData           = 1 << 20
	MaxMutationFileSize int64 = 1 << 40
)

// ReplaceMode describes the required destination publication semantics, not
// an authorization to overwrite an unchecked file. Empty is legacy only.
type ReplaceMode string

const (
	ReplaceAtomicDestination ReplaceMode = "atomic-destination"
	ReplaceRetainedStaged    ReplaceMode = "retained-staged"
)

// NativeReadonlyMode is an exact attribute projection for regular files,
// not a POSIX owner/group/other ACL translation. Private 0400/0600
// transitions require an already verified private ACL.
func NativeReadonlyMode(mode uint32) bool {
	return mode == 0444 || mode == 0666 || mode == 0400 || mode == 0600
}

type CreatePermissionMode string

const (
	CreateInheritNativeACL CreatePermissionMode = "inherit-native-acl"
	CreatePrivateNativeACL CreatePermissionMode = "private-native-acl"
)

func NativeACLPrivateCreateAllowed(directory bool, mode uint32) bool {
	if directory {
		return mode == 0700
	}
	return mode == 0600
}

// NativeACLCreateAllowed permits the broad native projection by default.
// Explicit opt-in permits common shared/project modes, but never a private
// or group-only mode: native inheritance cannot guarantee that privacy.
func NativeACLCreateAllowed(directory bool, mode uint32, optIn bool) bool {
	if directory {
		return mode == 0777 || (optIn && (mode == 0755 || mode == 0775))
	}
	return mode == 0666 || (optIn && (mode == 0644 || mode == 0664))
}

type MutationRequest struct {
	CreatePermissionMode      CreatePermissionMode `json:"createPermissionMode,omitempty"`
	ReplaceMode               ReplaceMode          `json:"replaceMode,omitempty"`
	Times                     *FileTimes           `json:"times,omitempty"`
	ID                        string               `json:"id"`
	Operation                 string               `json:"operation"`
	Path                      string               `json:"path"`
	ParentIdentity            string               `json:"parentIdentity"`
	Destination               string               `json:"destination,omitempty"`
	DestinationParentIdentity string               `json:"destinationParentIdentity,omitempty"`
	DestinationExpected       *MountMetadata       `json:"destinationExpected,omitempty"`
	Expected                  *MountMetadata       `json:"expected,omitempty"`
	LinkTarget                string               `json:"linkTarget,omitempty"`
	Mode                      uint32               `json:"mode,omitempty"`
	Offset                    int64                `json:"offset,omitempty"`
	Data                      []byte               `json:"data,omitempty"`
	Size                      int64                `json:"size,omitempty"`
}

// Rejected means no mutation was attempted (or an exclusive creation failed
// with EEXIST). Ambiguous is never success, even if bytes reached disk.
type MutationResult struct {
	ID       string         `json:"id"`
	State    string         `json:"state"`
	Code     string         `json:"code,omitempty"`
	Metadata *MountMetadata `json:"metadata,omitempty"`
	Written  int            `json:"written,omitempty"`
	// AppendPrevious is the authority-verified preimage of a committed handle append.
	// It is persisted with the result, never inferred from a later lookup.
	AppendPrevious *MountMetadata `json:"appendPrevious,omitempty"`
}

// A nil timestamp preserves that field. Now is resolved by the authority,
// not by the agent host's clock. Explicit times are Unix nanoseconds.
type FileTimestamp struct {
	Now bool  `json:"now,omitempty"`
	NS  int64 `json:"ns"`
}
type FileTimes struct {
	Access   *FileTimestamp `json:"access,omitempty"`
	Modified *FileTimestamp `json:"modified,omitempty"`
}

func (t *FileTimes) Valid() bool {
	if t == nil || (t.Access == nil && t.Modified == nil) {
		return false
	}
	for _, v := range []*FileTimestamp{t.Access, t.Modified} {
		if v != nil && (v.NS < 0 || (v.Now && v.NS != 0)) {
			return false
		}
	}
	return true
}
