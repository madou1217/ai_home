package networkidentity

import (
	"context"
	"crypto/sha256"
	"errors"
)

// Full L0, with no value converted to text and no unbounded row slice.
// The recognized D0 tables all have one declared integer primary key:
// catalog revision, or id. ORDER BY that key uses its existing B-tree;
// no all-column external sort/temp file or new SQL connection is needed.
func hierarchicalImportWitnessL0(ctx context.Context, q schemaFenceQueryer, tables []string, physicalBytes int64) (sum [32]byte, err error) {
	if physicalBytes < 100 || physicalBytes > schemaFenceWitnessLimit {
		return sum, ErrClipboardHierarchicalImportWitnessBefore
	}
	h := sha256.New()
	if e := compactHashValue(h, "w7-import-WB-L0/1"); e != nil {
		return sum, e
	}
	var totalRows int64
	for _, table := range tables {
		if e := ctx.Err(); e != nil {
			return sum, e
		}
		if e := compactHashValue(h, table); e != nil {
			return sum, e
		}
		pk := "id"
		if table == "metadata_archive_catalog" {
			pk = "revision"
		}
		r, e := q.QueryContext(ctx, "SELECT * FROM main."+compactQuote(table)+" ORDER BY "+compactQuote(pk))
		if e != nil {
			return sum, e
		}
		columns, e := r.Columns()
		if e != nil {
			return sum, errors.Join(e, r.Close())
		}
		if len(columns) == 0 || len(columns) > 64 {
			return sum, errors.Join(ErrClipboardHierarchicalImportWitnessBefore, r.Close())
		}
		for _, col := range columns {
			if e = compactHashValue(h, col); e != nil {
				return sum, errors.Join(e, r.Close())
			}
		}
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		var count int64
		for r.Next() {
			if e = ctx.Err(); e != nil {
				return sum, errors.Join(e, r.Close())
			}
			// Even a zero-payload record occupies physical bytes; this conservative
			// bound derives from the already enforced <=1MiB file, not a new archive
			// capacity constant or permission to remove any retained old row.
			if totalRows >= physicalBytes {
				return sum, errors.Join(ErrClipboardHierarchicalImportWitnessBefore, r.Close())
			}
			if e = r.Scan(ptrs...); e != nil {
				return sum, errors.Join(e, r.Close())
			}
			if e = compactHashValue(h, "row"); e != nil {
				return sum, errors.Join(e, r.Close())
			}
			for _, value := range values {
				switch v := value.(type) {
				case string:
					if int64(len(v)) > physicalBytes {
						return sum, errors.Join(ErrClipboardHierarchicalImportWitnessBefore, r.Close())
					}
				case []byte:
					if int64(len(v)) > physicalBytes {
						return sum, errors.Join(ErrClipboardHierarchicalImportWitnessBefore, r.Close())
					}
				}
				if e = compactHashValue(h, value); e != nil {
					return sum, errors.Join(e, r.Close())
				}
			}
			clear(values)
			count++
			totalRows++
		}
		if e = errors.Join(r.Err(), r.Close()); e != nil {
			return sum, e
		}
		if e = compactHashValue(h, count); e != nil {
			return sum, e
		}
		if e = compactHashValue(h, "end-table"); e != nil {
			return sum, e
		}
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}
