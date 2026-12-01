package clipboardstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	streamReferenceRowLimit   = 10000
	streamReferenceJSONBudget = 8 << 20
)

// streamReferenceCount aggregates the rows that reference one stream digest.
type streamReferenceCount struct {
	Rows        int
	OtherSHA    int
	SoftDeleted int
}

// streamReferences is the read-only result of scanning clipboard item file
// references for stream package evidence.
type streamReferences struct {
	ByDigest     map[string]streamReferenceCount
	AncestorRows int
	Incomplete   bool
}

// blocksMissing reports whether a digest that is not present on disk is still
// referenced by clipboard state and therefore must not be treated as missing.
func (r streamReferences) blocksMissing(digest string) bool {
	return r.Incomplete || r.AncestorRows > 0 || r.ByDigest[digest].Rows > 0
}

// scanStreamReferences reads clipboard item file references without mutating
// clipboard state. It never reads referenced paths from the filesystem; only
// the supplied stream root is resolved for alias comparison.
func (s *Store) scanStreamReferences(ctx context.Context, root string) (streamReferences, error) {
	return scanStreamReferencesWith(ctx, root, s.db)
}

type streamReferenceQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func scanStreamReferencesWith(ctx context.Context, root string, q streamReferenceQuerier) (streamReferences, error) {
	refs := streamReferences{ByDigest: make(map[string]streamReferenceCount)}

	aliases := make([]string, 0, 2)
	addAlias := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		for _, existing := range aliases {
			if strings.EqualFold(existing, clean) {
				return
			}
		}
		aliases = append(aliases, clean)
	}

	if !filepath.IsAbs(root) {
		refs.Incomplete = true
	}
	addAlias(root)
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		addAlias(resolved)
	} else {
		// Without a resolved alias we cannot prove an ancestor reference is
		// unrelated to the stream root.
		refs.Incomplete = true
	}

	const query = `SELECT sha256, substr(CAST(files_json AS BLOB), 1, 8388609), length(CAST(files_json AS BLOB)), deleted FROM clipboard_items WHERE files_json IS NULL OR files_json <> '[]' LIMIT 10001`

	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return streamReferences{}, err
	}
	defer rows.Close()

	scanned := 0
	budgetUsed := 0

	for rows.Next() {
		scanned++
		if scanned > streamReferenceRowLimit {
			refs.Incomplete = true
			break
		}

		if err := ctx.Err(); err != nil {
			return streamReferences{}, err
		}
		var rowSHA string
		var filesPrefix []byte
		var filesLen int64
		var deleted int
		if err := rows.Scan(&rowSHA, &filesPrefix, &filesLen, &deleted); err != nil {
			return streamReferences{}, err
		}
		if filesLen < 0 || filesLen > int64(streamReferenceJSONBudget-budgetUsed) {
			refs.Incomplete = true
			break
		}
		budgetUsed += int(filesLen)
		var entries []string
		if err := json.Unmarshal(filesPrefix, &entries); err != nil || entries == nil || !utf8.Valid(filesPrefix) {
			refs.Incomplete = true
			continue
		}
		seen := make(map[string]struct{})
		for _, refPath := range entries {
			if err := ctx.Err(); err != nil {
				return streamReferences{}, err
			}
			classifyStreamReference(refPath, strings.ToLower(rowSHA), deleted != 0, aliases, &refs, seen)
		}
	}

	if err := rows.Err(); err != nil {
		return streamReferences{}, err
	}

	return refs, nil
}

func classifyStreamReference(refPath, rowSHA string, deleted bool, aliases []string, refs *streamReferences, seen map[string]struct{}) {
	if refPath == "" || strings.TrimSpace(refPath) != refPath || strings.ContainsRune(refPath, 0) {
		refs.Incomplete = true
		return
	}

	lower := strings.ToLower(refPath)
	if strings.Contains(refPath, "://") || strings.HasPrefix(lower, "file:") {
		refs.Incomplete = true
		return
	}
	if !filepath.IsAbs(refPath) || filepath.Clean(refPath) != refPath || (filepath.Separator == '/' && strings.Contains(refPath, `\`)) {
		refs.Incomplete = true
		return
	}

	refPath = filepath.Clean(refPath)

	// The root itself and any ancestor of the root are global blockers: a
	// package below such a reference cannot be proven missing.
	for _, alias := range aliases {
		if _, ok := streamReferenceRelative(refPath, alias); ok {
			if _, done := seen[""]; !done {
				refs.AncestorRows++
				seen[""] = struct{}{}
			}
			return
		}
	}

	for _, alias := range aliases {
		rel, ok := streamReferenceRelative(alias, refPath)
		if !ok {
			continue
		}
		if rel == "" {
			if _, done := seen[""]; !done {
				refs.AncestorRows++
				seen[""] = struct{}{}
			}
			return
		}

		first := rel
		if idx := strings.Index(first, string(filepath.Separator)); idx >= 0 {
			first = first[:idx]
		}
		digest := strings.ToLower(first)
		if !isValidSHA256Hex(digest) {
			return
		}
		if _, done := seen[digest]; done {
			return
		}
		seen[digest] = struct{}{}

		count := refs.ByDigest[digest]
		count.Rows++
		if digest != rowSHA {
			count.OtherSHA++
		}
		if deleted {
			count.SoftDeleted++
		}
		refs.ByDigest[digest] = count
		return
	}
}

// streamReferenceRelative reports whether target is base itself or lies below
// base, returning the lexical relative suffix. Comparison is case-folded and
// purely lexical; no filesystem access is performed.
func streamReferenceRelative(base, target string) (string, bool) {
	base = strings.ToLower(filepath.Clean(base))
	target = strings.ToLower(filepath.Clean(target))
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return rel, true
}
